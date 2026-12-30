package evolution

import "errors"

// Domain sentinel errors from DATA_CONTRACTS.md section 9. Returned errors
// wrap these with fixed phrases and never include candidate or secret text.
var (
	ErrDisabled            = errors.New("evolution disabled")
	ErrInvalidConfig       = errors.New("invalid evolution config")
	ErrKillSwitch          = errors.New("evolution kill switch active")
	ErrInvalidCandidate    = errors.New("invalid candidate")
	ErrSensitiveData       = errors.New("sensitive data rejected")
	ErrIDConflict          = errors.New("id conflict")
	ErrStale               = errors.New("stale evolution dependency")
	ErrCASConflict         = errors.New("cas conflict")
	ErrNotFound            = errors.New("not found")
	ErrStoreBusy           = errors.New("store busy")
	ErrCorruptStore        = errors.New("corrupt store")
	ErrIsolationUnverified = errors.New("isolation unverified")
	ErrGateNotPromoted     = errors.New("gate did not promote")
	ErrRunnerUnavailable   = errors.New("runner unavailable")
	ErrIO                  = errors.New("evolution io failure")
)

// ErrorClass identifies narrow, package-owned error outcomes without coupling
// callers to error text. ErrorClassNone means no explicit classification was
// attached.
type ErrorClass uint8

const (
	ErrorClassNone ErrorClass = iota
	ErrorClassFinalConfirmationFailed
	ErrorClassStaleEvidence
)

type classifiedError struct {
	class ErrorClass
	err   error
}

func (e *classifiedError) Error() string {
	return e.err.Error()
}

func (e *classifiedError) Unwrap() error {
	return e.err
}

func validErrorClass(class ErrorClass) bool {
	switch class {
	case ErrorClassFinalConfirmationFailed, ErrorClassStaleEvidence:
		return true
	default:
		return false
	}
}

func classifyError(err error, class ErrorClass) error {
	if err == nil || !validErrorClass(class) {
		return err
	}
	return &classifiedError{class: class, err: err}
}

func preserveErrorClass(source, mapped error) error {
	if class := ClassifyError(source); class != ErrorClassNone {
		return classifyError(mapped, class)
	}
	return mapped
}

// ClassifyError returns only classifications explicitly attached by this
// package. It never inspects err.Error().
func ClassifyError(err error) ErrorClass {
	if err == nil {
		return ErrorClassNone
	}
	var classified *classifiedError
	if !errors.As(err, &classified) || classified == nil {
		return ErrorClassNone
	}
	if !validErrorClass(classified.class) {
		return ErrorClassNone
	}
	return classified.class
}

// errStrictJSON is an internal classification error so later decoders can map
// malformed input to the sentinel appropriate to their object type.
var errStrictJSON = errors.New("malformed strict json")
