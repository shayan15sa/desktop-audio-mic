//go:build windows

package backend

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/shayan15sa/desktop-audio-mic/internal/ring"
	"golang.org/x/sys/windows"
)

const (
	clsctxAll = 0x17

	eRender  = 0
	eCapture = 1

	eConsole = 0

	deviceStateActive = 0x00000001
	stgmRead          = 0x00000000

	audclntSharemodeShared = 0

	audclntStreamFlagsLoopback          = 0x00020000
	audclntStreamFlagsSrcDefaultQuality = 0x08000000
	audclntStreamFlagsAutoconvertPCM    = 0x80000000

	audclntBufferFlagsSilent = 0x2

	waveFormatTagPCM        = 1
	waveFormatTagIEEEFloat  = 3
	waveFormatTagExtensible = 0xFFFE

	vtLPWSTR = 31

	hresultOK                     uint32 = 0x00000000
	hresultFalse                  uint32 = 0x00000001
	hresultRPCChangedMode         uint32 = 0x80010106
	hresultNotFound               uint32 = 0x80070490
	audclntEDeviceInvalidated     uint32 = 0x88890004
	audclntEUnsupportedFormat     uint32 = 0x88890008
	audclntEDeviceInUse           uint32 = 0x8889000A
	audclntEEndpointCreateFailed  uint32 = 0x8889000F
	audclntEExclusiveModeNotAllow uint32 = 0x8889000E
)

var (
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	modOle32    = windows.NewLazySystemDLL("ole32.dll")
	modAvrt     = windows.NewLazySystemDLL("avrt.dll")

	procLstrlenW          = modKernel32.NewProc("lstrlenW")
	procLstrcpynW         = modKernel32.NewProc("lstrcpynW")
	procCoInitializeEx    = modOle32.NewProc("CoInitializeEx")
	procCoCreateInstance  = modOle32.NewProc("CoCreateInstance")
	procPropVariantClear  = modOle32.NewProc("PropVariantClear")
	procAvSetMmThreadChar = modAvrt.NewProc("AvSetMmThreadCharacteristicsW")
	procAvRevertMmThread  = modAvrt.NewProc("AvRevertMmThreadCharacteristics")

	clsidMMDeviceEnumerator = windows.GUID{Data1: 0xBCDE0395, Data2: 0xE52F, Data3: 0x467C, Data4: [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	iidIMMDeviceEnumerator  = windows.GUID{Data1: 0xA95664D2, Data2: 0x9614, Data3: 0x4F35, Data4: [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
	iidIAudioClient         = windows.GUID{Data1: 0x1CB9AD4C, Data2: 0xDBFA, Data3: 0x4C32, Data4: [8]byte{0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2}}
	iidIAudioCaptureClient  = windows.GUID{Data1: 0xC8ADBD64, Data2: 0xE71E, Data3: 0x48A0, Data4: [8]byte{0xA4, 0xDE, 0x18, 0x5C, 0x39, 0x5C, 0xD3, 0x17}}
	iidIAudioRenderClient   = windows.GUID{Data1: 0xF294ACFC, Data2: 0x3146, Data3: 0x4483, Data4: [8]byte{0xA7, 0xBF, 0xAD, 0xDC, 0xA7, 0xC2, 0x60, 0xE2}}

	ksDataFormatSubtypePCM       = windows.GUID{Data1: 0x00000001, Data2: 0x0000, Data3: 0x0010, Data4: [8]byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}}
	ksDataFormatSubtypeIEEEFloat = windows.GUID{Data1: 0x00000003, Data2: 0x0000, Data3: 0x0010, Data4: [8]byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}}

	pkeyDeviceFriendlyName = propertyKey{
		fmtid: windows.GUID{Data1: 0xA45C254E, Data2: 0xDF1C, Data3: 0x4EFD, Data4: [8]byte{0x80, 0x20, 0x67, 0xD1, 0x46, 0xA8, 0x50, 0xE0}},
		pid:   14,
	}
)

type propertyKey struct {
	fmtid windows.GUID
	pid   uint32
}

type propVariant struct {
	vt         uint16
	wReserved1 uint16
	wReserved2 uint16
	wReserved3 uint16
	val        uintptr
	pad        uintptr
}

// waveFormatEx matches C WAVEFORMATEX fields (18 bytes packed; Go pads total struct size to 20).
type waveFormatEx struct {
	FormatTag      uint16
	Channels       uint16
	SamplesPerSec  uint32
	AvgBytesPerSec uint32
	BlockAlign     uint16
	BitsPerSample  uint16
	CbSize         uint16
}

// waveFormatExtensible matches C WAVEFORMATEXTENSIBLE byte-for-byte (40 bytes)
// without embedding waveFormatEx (which would insert 2 bytes of padding at offset 18).
type waveFormatExtensible struct {
	FormatTag          uint16
	Channels           uint16
	SamplesPerSec      uint32
	AvgBytesPerSec     uint32
	BlockAlign         uint16
	BitsPerSample      uint16
	CbSize             uint16
	ValidBitsPerSample uint16
	ChannelMask        uint32
	SubFormat          windows.GUID
}

func makeStereoFloat32Extensible(sampleRate uint32) waveFormatExtensible {
	const channels = 2
	const bits = 32
	const blockAlign = channels * (bits / 8)
	return waveFormatExtensible{
		FormatTag:          waveFormatTagExtensible,
		Channels:           channels,
		SamplesPerSec:      sampleRate,
		AvgBytesPerSec:     sampleRate * blockAlign,
		BlockAlign:         blockAlign,
		BitsPerSample:      bits,
		CbSize:             22,
		ValidBitsPerSample: bits,
		ChannelMask:        0x3, // SPEAKER_FRONT_LEFT | SPEAKER_FRONT_RIGHT
		SubFormat:          ksDataFormatSubtypeIEEEFloat,
	}
}

func parseWaveFormat(wf *waveFormatEx) (SampleFormat, error) {
	if wf == nil {
		return SampleFormat{}, errors.New("nil WAVEFORMATEX")
	}
	sf := SampleFormat{
		SampleRate:    wf.SamplesPerSec,
		Channels:      wf.Channels,
		BitsPerSample: wf.BitsPerSample,
		ValidBits:     wf.BitsPerSample,
	}
	switch wf.FormatTag {
	case waveFormatTagPCM:
		sf.IsFloat = false
	case waveFormatTagIEEEFloat:
		sf.IsFloat = true
	case waveFormatTagExtensible:
		if wf.CbSize < 22 {
			return SampleFormat{}, fmt.Errorf("WAVEFORMATEXTENSIBLE cbSize too small (%d)", wf.CbSize)
		}
		ext := (*waveFormatExtensible)(unsafe.Pointer(wf))
		if ext.ValidBitsPerSample > 0 {
			sf.ValidBits = ext.ValidBitsPerSample
		}
		switch ext.SubFormat {
		case ksDataFormatSubtypeIEEEFloat:
			sf.IsFloat = true
		case ksDataFormatSubtypePCM:
			sf.IsFloat = false
		default:
			return SampleFormat{}, fmt.Errorf("unsupported WASAPI SubFormat %s", ext.SubFormat.String())
		}
	default:
		return SampleFormat{}, fmt.Errorf("unsupported WASAPI format tag 0x%x", wf.FormatTag)
	}
	if sf.Channels == 0 || sf.SampleRate == 0 || (sf.BitsPerSample != 16 && sf.BitsPerSample != 24 && sf.BitsPerSample != 32) {
		return SampleFormat{}, fmt.Errorf("unsupported stream parameters: %d Hz, %d ch, %d-bit", sf.SampleRate, sf.Channels, sf.BitsPerSample)
	}
	return sf, nil
}

type comObject struct {
	vtbl *[32]uintptr
}

func comSlot(obj unsafe.Pointer, slot uintptr) uintptr {
	return (*comObject)(obj).vtbl[slot]
}

func comRelease(obj unsafe.Pointer) {
	if obj == nil {
		return
	}
	_, _, _ = syscall.SyscallN(comSlot(obj, 2), uintptr(obj))
}

func comCall1(obj unsafe.Pointer, slot uintptr, a1 uintptr) uint32 {
	r0, _, _ := syscall.SyscallN(comSlot(obj, slot), uintptr(obj), a1)
	return uint32(r0)
}

func comCall2(obj unsafe.Pointer, slot uintptr, a1, a2 uintptr) uint32 {
	r0, _, _ := syscall.SyscallN(comSlot(obj, slot), uintptr(obj), a1, a2)
	return uint32(r0)
}

func comCall3(obj unsafe.Pointer, slot uintptr, a1, a2, a3 uintptr) uint32 {
	r0, _, _ := syscall.SyscallN(comSlot(obj, slot), uintptr(obj), a1, a2, a3)
	return uint32(r0)
}

func comCall4(obj unsafe.Pointer, slot uintptr, a1, a2, a3, a4 uintptr) uint32 {
	r0, _, _ := syscall.SyscallN(comSlot(obj, slot), uintptr(obj), a1, a2, a3, a4)
	return uint32(r0)
}

func comCall5(obj unsafe.Pointer, slot uintptr, a1, a2, a3, a4, a5 uintptr) uint32 {
	r0, _, _ := syscall.SyscallN(comSlot(obj, slot), uintptr(obj), a1, a2, a3, a4, a5)
	return uint32(r0)
}

func comCall6(obj unsafe.Pointer, slot uintptr, a1, a2, a3, a4, a5, a6 uintptr) uint32 {
	r0, _, _ := syscall.SyscallN(comSlot(obj, slot), uintptr(obj), a1, a2, a3, a4, a5, a6)
	return uint32(r0)
}

func comCall0(obj unsafe.Pointer, slot uintptr) uint32 {
	r0, _, _ := syscall.SyscallN(comSlot(obj, slot), uintptr(obj))
	return uint32(r0)
}

func hresultSucceeded(hr uint32) bool {
	return int32(hr) >= 0
}

func formatWASAPIError(op string, deviceName string, hr uint32) error {
	switch hr {
	case audclntEDeviceInUse, audclntEExclusiveModeNotAllow:
		return fmt.Errorf("audio device %q is in use in exclusive mode by another application; close that app or disable exclusive mode in Windows Sound settings", deviceName)
	case audclntEDeviceInvalidated:
		return fmt.Errorf("audio device %q was disconnected or invalidated", deviceName)
	case audclntEEndpointCreateFailed:
		return fmt.Errorf("failed to open audio endpoint %q (HRESULT 0x%08X)", deviceName, hr)
	default:
		return fmt.Errorf("%s for %q failed (HRESULT 0x%08X)", op, deviceName, hr)
	}
}

func coInitMTA() (needUninit bool, err error) {
	r0, _, _ := procCoInitializeEx.Call(0, windows.COINIT_MULTITHREADED)
	hr := uint32(r0)
	switch hr {
	case hresultOK, hresultFalse:
		return true, nil
	case hresultRPCChangedMode:
		return false, nil
	default:
		return false, fmt.Errorf("CoInitializeEx failed (HRESULT 0x%08X)", hr)
	}
}

func createMMDeviceEnumerator() (unsafe.Pointer, error) {
	var enum unsafe.Pointer
	r0, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)),
		0,
		clsctxAll,
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)),
		uintptr(unsafe.Pointer(&enum)),
	)
	hr := uint32(r0)
	if !hresultSucceeded(hr) || enum == nil {
		return nil, fmt.Errorf("CoCreateInstance(MMDeviceEnumerator) failed (HRESULT 0x%08X)", hr)
	}
	return enum, nil
}

func readUTF16FromAddr(addr uintptr) string {
	if addr == 0 {
		return ""
	}
	n, _, _ := procLstrlenW.Call(addr)
	if n == 0 || n > 4096 {
		return ""
	}
	buf := make([]uint16, n+1)
	_, _, _ = procLstrcpynW.Call(uintptr(unsafe.Pointer(&buf[0])), addr, n+1)
	return windows.UTF16ToString(buf)
}

func getDeviceInfo(dev unsafe.Pointer) (id, friendlyName string, err error) {
	var idPtr *uint16
	hr := comCall1(dev, 5, uintptr(unsafe.Pointer(&idPtr))) // IMMDevice::GetId
	if !hresultSucceeded(hr) {
		return "", "", fmt.Errorf("IMMDevice::GetId failed (HRESULT 0x%08X)", hr)
	}
	id = windows.UTF16PtrToString(idPtr)
	windows.CoTaskMemFree(unsafe.Pointer(idPtr))

	var propStore unsafe.Pointer
	hr = comCall2(dev, 4, stgmRead, uintptr(unsafe.Pointer(&propStore))) // IMMDevice::OpenPropertyStore
	if !hresultSucceeded(hr) {
		return id, id, nil
	}
	defer comRelease(propStore)

	var pv propVariant
	hr = comCall2(propStore, 5, uintptr(unsafe.Pointer(&pkeyDeviceFriendlyName)), uintptr(unsafe.Pointer(&pv))) // IPropertyStore::GetValue
	if hresultSucceeded(hr) {
		defer procPropVariantClear.Call(uintptr(unsafe.Pointer(&pv)))
		if pv.vt == vtLPWSTR && pv.val != 0 {
			friendlyName = readUTF16FromAddr(pv.val)
		}
	}
	if friendlyName == "" {
		friendlyName = id
	}
	return id, friendlyName, nil
}

func getDefaultRenderEndpointID(enum unsafe.Pointer) (string, string, error) {
	var defDev unsafe.Pointer
	hr := comCall3(enum, 4, eRender, eConsole, uintptr(unsafe.Pointer(&defDev))) // GetDefaultAudioEndpoint
	if hr == hresultNotFound {
		return "", "", nil
	}
	if !hresultSucceeded(hr) || defDev == nil {
		return "", "", fmt.Errorf("GetDefaultAudioEndpoint failed (HRESULT 0x%08X)", hr)
	}
	defer comRelease(defDev)
	return getDeviceInfo(defDev)
}

func enumActiveEndpoints(dataFlow uint32) ([]Output, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	uninit, err := coInitMTA()
	if err != nil {
		return nil, err
	}
	if uninit {
		defer windows.CoUninitialize()
	}

	enum, err := createMMDeviceEnumerator()
	if err != nil {
		return nil, err
	}
	defer comRelease(enum)

	var defaultID string
	if dataFlow == eRender {
		defaultID, _, _ = getDefaultRenderEndpointID(enum)
	}

	var coll unsafe.Pointer
	hr := comCall3(enum, 3, uintptr(dataFlow), deviceStateActive, uintptr(unsafe.Pointer(&coll))) // EnumAudioEndpoints
	if !hresultSucceeded(hr) || coll == nil {
		return nil, fmt.Errorf("EnumAudioEndpoints failed (HRESULT 0x%08X)", hr)
	}
	defer comRelease(coll)

	var count uint32
	hr = comCall1(coll, 3, uintptr(unsafe.Pointer(&count))) // IMMDeviceCollection::GetCount
	if !hresultSucceeded(hr) {
		return nil, fmt.Errorf("IMMDeviceCollection::GetCount failed (HRESULT 0x%08X)", hr)
	}

	out := make([]Output, 0, count)
	for i := uint32(0); i < count; i++ {
		var dev unsafe.Pointer
		hr = comCall2(coll, 4, uintptr(i), uintptr(unsafe.Pointer(&dev))) // IMMDeviceCollection::Item
		if !hresultSucceeded(hr) || dev == nil {
			continue
		}
		id, name, derr := getDeviceInfo(dev)
		comRelease(dev)
		if derr != nil {
			continue
		}
		out = append(out, Output{
			ID:        id,
			Name:      name,
			IsDefault: id == defaultID && defaultID != "",
		})
	}
	return out, nil
}

type wasapiBackend struct {
	mu    sync.Mutex
	mutex windows.Handle
}

// New returns the Windows WASAPI audio backend.
func New() Backend {
	return &wasapiBackend{}
}

func (b *wasapiBackend) acquireMutex() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.mutex != 0 {
		return nil
	}
	name, err := windows.UTF16PtrFromString(`Local\DesktopAudioMic`)
	if err != nil {
		return err
	}
	h, err := windows.CreateMutex(nil, false, name)
	if err != nil {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return errors.New("another instance of desktop-audio-mic is already running")
		}
		return fmt.Errorf("create single-instance mutex: %w", err)
	}
	b.mutex = h
	return nil
}

// Close releases the Windows single-instance named mutex.
func (b *wasapiBackend) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.mutex == 0 {
		return nil
	}
	err := windows.CloseHandle(b.mutex)
	b.mutex = 0
	return err
}

func (b *wasapiBackend) CheckPrerequisites() error {
	if err := b.acquireMutex(); err != nil {
		return err
	}
	allRender, err := enumActiveEndpoints(eRender)
	if err != nil {
		return err
	}
	cables := DetectCables(allRender)
	if len(cables) == 0 {
		return errors.New(VirtualCableSetupMessage)
	}
	return nil
}

func (b *wasapiBackend) ListOutputs() ([]Output, error) {
	allRender, err := enumActiveEndpoints(eRender)
	if err != nil {
		return nil, err
	}
	outputs := ExcludeCables(allRender)
	if len(outputs) == 0 {
		return nil, errors.New("no outputs found")
	}
	return outputs, nil
}

func (b *wasapiBackend) ListDestinations() ([]Output, error) {
	allRender, err := enumActiveEndpoints(eRender)
	if err != nil {
		return nil, err
	}
	cables := DetectCables(allRender)
	if len(cables) == 0 {
		return nil, errors.New(VirtualCableSetupMessage)
	}
	return cables, nil
}

func (b *wasapiBackend) Start(ctx context.Context, outputID string) (Session, error) {
	cables, err := b.ListDestinations()
	if err != nil {
		return nil, err
	}
	return b.StartTo(ctx, outputID, cables[0].ID)
}

func (b *wasapiBackend) StartTo(ctx context.Context, outputID, destID string) (Session, error) {
	if err := b.acquireMutex(); err != nil {
		return nil, err
	}

	allRender, err := enumActiveEndpoints(eRender)
	if err != nil {
		return nil, err
	}
	var srcDev, dstDev Output
	var hasSrc, hasDst bool
	for _, dev := range allRender {
		if dev.ID == outputID {
			srcDev = dev
			hasSrc = true
		}
		if dev.ID == destID {
			dstDev = dev
			hasDst = true
		}
	}
	if !hasSrc {
		return nil, fmt.Errorf("selected output device is no longer available")
	}
	if !hasDst {
		return nil, fmt.Errorf("selected virtual cable is no longer available")
	}
	if err := ValidateSourceAndDestination(srcDev, dstDev); err != nil {
		return nil, err
	}

	captures, err := enumActiveEndpoints(eCapture)
	if err != nil {
		return nil, err
	}
	captureNames := make([]string, 0, len(captures))
	for _, c := range captures {
		captureNames = append(captureNames, c.Name)
	}
	micName := ResolvePairedMicName(dstDev.Name, captureNames)

	sessCtx, sessCancel := context.WithCancel(ctx)
	s := &wasapiSession{
		micName:    micName,
		destID:     dstDev.ID,
		stopCancel: sessCancel,
		warningsCh: make(chan string, 4),
		doneCh:     make(chan error, 1),
		capDone:    make(chan struct{}),
		renDone:    make(chan struct{}),
		monDone:    make(chan struct{}),
	}

	capReady := make(chan captureInitResult, 1)
	renReady := make(chan error, 1)
	goSignal := make(chan struct{})

	go s.runCapture(sessCtx, srcDev, capReady, goSignal)
	ci := <-capReady
	if ci.err != nil {
		sessCancel()
		<-s.capDone
		close(s.renDone)
		close(s.monDone)
		return nil, ci.err
	}

	go s.runRender(sessCtx, dstDev, ci.rate, ci.rb, renReady, goSignal)
	if rerr := <-renReady; rerr != nil {
		sessCancel()
		<-s.capDone
		<-s.renDone
		close(s.monDone)
		return nil, rerr
	}

	close(goSignal)
	go s.runMonitor(sessCtx)

	return s, nil
}

type wasapiSession struct {
	micName    string
	destID     string
	stopOnce   sync.Once
	stopCancel context.CancelFunc

	warningsCh chan string
	doneOnce   sync.Once
	doneCh     chan error

	capDone chan struct{}
	renDone chan struct{}
	monDone chan struct{}
}

func (s *wasapiSession) MicName() string {
	return s.micName
}

func (s *wasapiSession) StopMessage() string {
	return "Stopped. Virtual microphone routing stopped."
}

func (s *wasapiSession) Warnings() <-chan string {
	return s.warningsCh
}

func (s *wasapiSession) Done() <-chan error {
	return s.doneCh
}

func (s *wasapiSession) fail(err error) {
	s.doneOnce.Do(func() {
		if err != nil {
			s.doneCh <- err
		}
		close(s.doneCh)
		s.stopCancel()
	})
}

func (s *wasapiSession) finishClean() {
	s.doneOnce.Do(func() {
		close(s.doneCh)
	})
}

func (s *wasapiSession) Stop() error {
	s.stopOnce.Do(func() {
		s.stopCancel()
		waitCh := make(chan struct{})
		go func() {
			<-s.capDone
			<-s.renDone
			<-s.monDone
			close(waitCh)
		}()
		select {
		case <-waitCh:
		case <-time.After(3 * time.Second):
		}
		s.finishClean()
	})
	return nil
}

func boostThreadMMCSS() windows.Handle {
	taskName, err := windows.UTF16PtrFromString("Pro Audio")
	if err != nil {
		return 0
	}
	var taskIndex uint32
	h, _, _ := procAvSetMmThreadChar.Call(uintptr(unsafe.Pointer(taskName)), uintptr(unsafe.Pointer(&taskIndex)))
	if h == 0 {
		taskName, err = windows.UTF16PtrFromString("Audio")
		if err == nil {
			h, _, _ = procAvSetMmThreadChar.Call(uintptr(unsafe.Pointer(taskName)), uintptr(unsafe.Pointer(&taskIndex)))
		}
	}
	return windows.Handle(h)
}

func revertThreadMMCSS(h windows.Handle) {
	if h != 0 {
		_, _, _ = procAvRevertMmThread.Call(uintptr(h))
	}
}

func openAudioClientForID(deviceID, deviceName string) (unsafe.Pointer, error) {
	enum, err := createMMDeviceEnumerator()
	if err != nil {
		return nil, err
	}
	defer comRelease(enum)

	idUTF16, err := windows.UTF16PtrFromString(deviceID)
	if err != nil {
		return nil, err
	}
	var dev unsafe.Pointer
	hr := comCall2(enum, 5, uintptr(unsafe.Pointer(idUTF16)), uintptr(unsafe.Pointer(&dev))) // GetDevice
	if !hresultSucceeded(hr) || dev == nil {
		return nil, formatWASAPIError("IMMDeviceEnumerator::GetDevice", deviceName, hr)
	}
	defer comRelease(dev)

	var client unsafe.Pointer
	hr = comCall4(dev, 3, uintptr(unsafe.Pointer(&iidIAudioClient)), clsctxAll, 0, uintptr(unsafe.Pointer(&client))) // Activate
	if !hresultSucceeded(hr) || client == nil {
		return nil, formatWASAPIError("IMMDevice::Activate(IAudioClient)", deviceName, hr)
	}
	return client, nil
}

type captureInitResult struct {
	rate uint32
	rb   *ring.Buffer
	err  error
}

func (s *wasapiSession) runCapture(
	ctx context.Context,
	srcDev Output,
	ready chan<- captureInitResult,
	goSignal <-chan struct{},
) {
	defer close(s.capDone)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	uninit, err := coInitMTA()
	if err != nil {
		ready <- captureInitResult{err: err}
		return
	}
	if uninit {
		defer windows.CoUninitialize()
	}

	client, err := openAudioClientForID(srcDev.ID, srcDev.Name)
	if err != nil {
		ready <- captureInitResult{err: err}
		return
	}
	defer comRelease(client)

	var mixFmtPtr *waveFormatEx
	hr := comCall1(client, 8, uintptr(unsafe.Pointer(&mixFmtPtr))) // GetMixFormat
	if !hresultSucceeded(hr) || mixFmtPtr == nil {
		ready <- captureInitResult{err: formatWASAPIError("GetMixFormat", srcDev.Name, hr)}
		return
	}
	srcFmt, err := parseWaveFormat(mixFmtPtr)
	if err != nil {
		windows.CoTaskMemFree(unsafe.Pointer(mixFmtPtr))
		ready <- captureInitResult{err: err}
		return
	}

	const hns50ms = 500000
	hr = comCall6(
		client, 3, // Initialize
		audclntSharemodeShared,
		audclntStreamFlagsLoopback,
		uintptr(hns50ms),
		0,
		uintptr(unsafe.Pointer(mixFmtPtr)),
		0,
	)
	windows.CoTaskMemFree(unsafe.Pointer(mixFmtPtr))
	if !hresultSucceeded(hr) {
		ready <- captureInitResult{err: formatWASAPIError("IAudioClient::Initialize(loopback)", srcDev.Name, hr)}
		return
	}

	var capClient unsafe.Pointer
	hr = comCall2(client, 14, uintptr(unsafe.Pointer(&iidIAudioCaptureClient)), uintptr(unsafe.Pointer(&capClient))) // GetService
	if !hresultSucceeded(hr) || capClient == nil {
		ready <- captureInitResult{err: formatWASAPIError("GetService(IAudioCaptureClient)", srcDev.Name, hr)}
		return
	}
	defer comRelease(capClient)

	rb := ring.New(ring.DefaultConfig(int(srcFmt.SampleRate)))
	ready <- captureInitResult{rate: srcFmt.SampleRate, rb: rb}

	select {
	case <-goSignal:
	case <-ctx.Done():
		return
	}

	mmcss := boostThreadMMCSS()
	defer revertThreadMMCSS(mmcss)

	hr = comCall0(client, 10) // Start
	if !hresultSucceeded(hr) {
		s.fail(formatWASAPIError("IAudioClient::Start(capture)", srcDev.Name, hr))
		return
	}
	defer comCall0(client, 11) // Stop

	bpf := srcFmt.BytesPerFrame()
	stereoTmp := make([]float32, 0, int(srcFmt.SampleRate)/5*2)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		for {
			var packetFrames uint32
			hr = comCall1(capClient, 5, uintptr(unsafe.Pointer(&packetFrames))) // GetNextPacketSize
			if !hresultSucceeded(hr) {
				s.fail(formatWASAPIError("GetNextPacketSize", srcDev.Name, hr))
				return
			}
			if packetFrames == 0 {
				break
			}

			var dataPtr *byte
			var numFrames, flags uint32
			hr = comCall5(
				capClient, 3, // GetBuffer
				uintptr(unsafe.Pointer(&dataPtr)),
				uintptr(unsafe.Pointer(&numFrames)),
				uintptr(unsafe.Pointer(&flags)),
				0,
				0,
			)
			if !hresultSucceeded(hr) {
				s.fail(formatWASAPIError("IAudioCaptureClient::GetBuffer", srcDev.Name, hr))
				return
			}

			if numFrames > 0 {
				needed := int(numFrames) * 2
				if cap(stereoTmp) < needed {
					stereoTmp = make([]float32, needed)
				} else {
					stereoTmp = stereoTmp[:needed]
				}
				if flags&audclntBufferFlagsSilent != 0 || dataPtr == nil {
					clear(stereoTmp)
				} else {
					rawBytes := unsafe.Slice(dataPtr, int(numFrames)*bpf)
					DecodeToStereoFloat32(rawBytes, srcFmt, stereoTmp)
				}
				rb.Write(stereoTmp)
			}

			hr = comCall1(capClient, 4, uintptr(numFrames)) // ReleaseBuffer
			if !hresultSucceeded(hr) {
				s.fail(formatWASAPIError("IAudioCaptureClient::ReleaseBuffer", srcDev.Name, hr))
				return
			}
		}
	}
}

func (s *wasapiSession) runRender(
	ctx context.Context,
	dstDev Output,
	captureRate uint32,
	rb *ring.Buffer,
	ready chan<- error,
	goSignal <-chan struct{},
) {
	defer close(s.renDone)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	uninit, err := coInitMTA()
	if err != nil {
		ready <- err
		return
	}
	if uninit {
		defer windows.CoUninitialize()
	}

	client, err := openAudioClientForID(dstDev.ID, dstDev.Name)
	if err != nil {
		ready <- err
		return
	}
	defer comRelease(client)

	const hns50ms = 500000
	renderFmt := SampleFormat{
		SampleRate:    captureRate,
		Channels:      2,
		BitsPerSample: 32,
		ValidBits:     32,
		IsFloat:       true,
	}

	// Prefer WASAPI AUTOCONVERTPCM + SRC_DEFAULT_QUALITY using stereo float32 @ captureRate.
	extFmt := makeStereoFloat32Extensible(captureRate)
	hr := comCall6(
		client, 3,
		audclntSharemodeShared,
		audclntStreamFlagsAutoconvertPCM|audclntStreamFlagsSrcDefaultQuality,
		uintptr(hns50ms),
		0,
		uintptr(unsafe.Pointer(&extFmt)),
		0,
	)
	if hr == audclntEUnsupportedFormat {
		// Fall back to the cable's native mix format with pure-Go resampling + encoding.
		var mixPtr *waveFormatEx
		mhr := comCall1(client, 8, uintptr(unsafe.Pointer(&mixPtr)))
		if !hresultSucceeded(mhr) || mixPtr == nil {
			ready <- formatWASAPIError("GetMixFormat", dstDev.Name, mhr)
			return
		}
		nativeFmt, perr := parseWaveFormat(mixPtr)
		if perr != nil {
			windows.CoTaskMemFree(unsafe.Pointer(mixPtr))
			ready <- perr
			return
		}
		hr = comCall6(
			client, 3,
			audclntSharemodeShared,
			0,
			uintptr(hns50ms),
			0,
			uintptr(unsafe.Pointer(mixPtr)),
			0,
		)
		windows.CoTaskMemFree(unsafe.Pointer(mixPtr))
		if hresultSucceeded(hr) {
			renderFmt = nativeFmt
		}
	}
	if !hresultSucceeded(hr) {
		ready <- formatWASAPIError("IAudioClient::Initialize(render)", dstDev.Name, hr)
		return
	}

	var bufFrames uint32
	hr = comCall1(client, 4, uintptr(unsafe.Pointer(&bufFrames))) // GetBufferSize
	if !hresultSucceeded(hr) {
		ready <- formatWASAPIError("GetBufferSize", dstDev.Name, hr)
		return
	}

	var renClient unsafe.Pointer
	hr = comCall2(client, 14, uintptr(unsafe.Pointer(&iidIAudioRenderClient)), uintptr(unsafe.Pointer(&renClient))) // GetService
	if !hresultSucceeded(hr) || renClient == nil {
		ready <- formatWASAPIError("GetService(IAudioRenderClient)", dstDev.Name, hr)
		return
	}
	defer comRelease(renClient)

	ready <- nil

	select {
	case <-goSignal:
	case <-ctx.Done():
		return
	}

	mmcss := boostThreadMMCSS()
	defer revertThreadMMCSS(mmcss)

	// Pre-fill half the render buffer with silence before starting playback.
	initFrames := bufFrames / 2
	if initFrames > 0 {
		var pData *byte
		if phr := comCall2(renClient, 3, uintptr(initFrames), uintptr(unsafe.Pointer(&pData))); hresultSucceeded(phr) && pData != nil {
			clear(unsafe.Slice(pData, int(initFrames)*renderFmt.BytesPerFrame()))
			_ = comCall2(renClient, 4, uintptr(initFrames), 0)
		}
	}

	hr = comCall0(client, 10) // Start
	if !hresultSucceeded(hr) {
		s.fail(formatWASAPIError("IAudioClient::Start(render)", dstDev.Name, hr))
		return
	}
	defer comCall0(client, 11) // Stop

	bpf := renderFmt.BytesPerFrame()
	stereoBuf := make([]float32, int(bufFrames)*2)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		var padding uint32
		hr = comCall1(client, 6, uintptr(unsafe.Pointer(&padding))) // GetCurrentPadding
		if !hresultSucceeded(hr) {
			s.fail(formatWASAPIError("GetCurrentPadding", dstDev.Name, hr))
			return
		}
		if padding >= bufFrames {
			continue
		}
		framesToWrite := bufFrames - padding

		var pData *byte
		hr = comCall2(renClient, 3, uintptr(framesToWrite), uintptr(unsafe.Pointer(&pData))) // GetBuffer
		if !hresultSucceeded(hr) {
			s.fail(formatWASAPIError("IAudioRenderClient::GetBuffer", dstDev.Name, hr))
			return
		}
		if pData == nil {
			_ = comCall2(renClient, 4, 0, 0)
			continue
		}

		dstBytes := unsafe.Slice(pData, int(framesToWrite)*bpf)
		if renderFmt.SampleRate == captureRate {
			need := int(framesToWrite) * 2
			if cap(stereoBuf) < need {
				stereoBuf = make([]float32, need)
			} else {
				stereoBuf = stereoBuf[:need]
			}
			rb.Read(stereoBuf)
			EncodeFromStereoFloat32(stereoBuf, renderFmt, dstBytes)
		} else {
			// Fallback resampling when AUTOCONVERTPCM was not accepted.
			srcFrames := int(uint64(framesToWrite)*uint64(captureRate)/uint64(renderFmt.SampleRate) + 1)
			need := srcFrames * 2
			if cap(stereoBuf) < need {
				stereoBuf = make([]float32, need)
			} else {
				stereoBuf = stereoBuf[:need]
			}
			rb.Read(stereoBuf)
			resampled := ResampleStereoLinear(stereoBuf, captureRate, renderFmt.SampleRate)
			if len(resampled) < int(framesToWrite)*2 {
				padded := make([]float32, int(framesToWrite)*2)
				copy(padded, resampled)
				resampled = padded
			}
			EncodeFromStereoFloat32(resampled[:int(framesToWrite)*2], renderFmt, dstBytes)
		}

		hr = comCall2(renClient, 4, uintptr(framesToWrite), 0) // ReleaseBuffer
		if !hresultSucceeded(hr) {
			s.fail(formatWASAPIError("IAudioRenderClient::ReleaseBuffer", dstDev.Name, hr))
			return
		}
	}
}

func (s *wasapiSession) runMonitor(ctx context.Context) {
	defer close(s.monDone)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	uninit, err := coInitMTA()
	if err != nil {
		return
	}
	if uninit {
		defer windows.CoUninitialize()
	}

	enum, err := createMMDeviceEnumerator()
	if err != nil {
		return
	}
	defer comRelease(enum)

	warnedCableDefault := false
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			defID, defName, derr := getDefaultRenderEndpointID(enum)
			if derr != nil || defID == "" {
				continue
			}
			isCable := defID == s.destID || IsVirtualCable(defName)
			if isCable && !warnedCableDefault {
				warnedCableDefault = true
				select {
				case s.warningsCh <- fmt.Sprintf("Warning: Windows default output changed to %q. Switch Windows output back to your speakers/headphones to avoid silence or feedback.", defName):
				default:
				}
			} else if !isCable {
				warnedCableDefault = false
			}
		}
	}
}
