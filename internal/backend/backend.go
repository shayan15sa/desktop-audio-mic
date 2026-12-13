package backend

import "context"

// Output represents an audio output device that can be selected for sharing,
// or a destination virtual cable endpoint on platforms that require one.
type Output struct {
	ID        string
	Name      string
	IsDefault bool
}

// Session represents an active desktop-audio-to-microphone sharing session.
type Session interface {
	// MicName returns the exact virtual microphone name the user should select.
	MicName() string
	// StopMessage returns a one-line confirmation message after stopping.
	StopMessage() string
	// Warnings emits non-fatal runtime warnings while sharing (may be nil).
	Warnings() <-chan string
	// Done closes when the session stops unexpectedly (sending an error) or via Stop().
	Done() <-chan error
	// Stop stops sharing and cleans up all resources. It is idempotent.
	Stop() error
}

// Backend abstracts platform-specific audio output discovery and virtual mic creation.
type Backend interface {
	CheckPrerequisites() error
	ListOutputs() ([]Output, error)
	Start(ctx context.Context, outputID string) (Session, error)
}

// DestinationChooser is an optional interface implemented by backends that route
// captured audio into a separate destination device (e.g., Windows virtual cables).
type DestinationChooser interface {
	ListDestinations() ([]Output, error)
	StartTo(ctx context.Context, outputID, destID string) (Session, error)
}
