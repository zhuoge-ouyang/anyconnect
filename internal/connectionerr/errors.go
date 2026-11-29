package connectionerr

import "fmt"

// Error carries a stable category and stage without changing the underlying cause.
type Error struct {
	Code  string
	Phase string
	Cause error
}

func (e *Error) Error() string { return fmt.Sprintf("%s (%s): %v", e.Code, e.Phase, e.Cause) }
func (e *Error) Unwrap() error { return e.Cause }

func Wrap(code, phase string, err error) error {
	if err == nil {
		return nil
	}
	return &Error{Code: code, Phase: phase, Cause: err}
}
