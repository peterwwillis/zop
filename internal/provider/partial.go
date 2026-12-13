package provider

// PartialError reports a streaming completion that failed after the model
// had already produced some text. Content holds that accumulated text, so a
// caller can persist what the user already saw instead of discarding it.
// Err is the underlying failure (for example a cancelled context or a dropped
// connection) and is exposed through Unwrap.
//
// Tool calls are deliberately not carried: fragments received before the
// failure are usually incomplete JSON and cannot be sent back to a provider.
type PartialError struct {
	Content string
	Err     error
}

// Error implements the error interface.
func (e *PartialError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		return "stream failed after partial content"
	}
	return e.Err.Error()
}

// Unwrap exposes the underlying failure for errors.Is/errors.As.
func (e *PartialError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}
