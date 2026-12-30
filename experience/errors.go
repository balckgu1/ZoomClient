package experience

import "errors"

// Domain sentinel errors from DATA_CONTRACTS.md section 7.1. Returned errors
// wrap these with fixed phrases and never echo raw input, evidence, or paths.
var (
	ErrDisabled       = errors.New("experience disabled")
	ErrInvalidConfig  = errors.New("invalid experience config")
	ErrScopeRejected  = errors.New("scope rejected")
	ErrKillSwitch     = errors.New("experience kill switch active")
	ErrInvalidCapture = errors.New("invalid capture input")
	ErrSensitiveData  = errors.New("sensitive data rejected")
	ErrInvalidQuery   = errors.New("invalid query")
	ErrStoreBusy      = errors.New("store busy")
	ErrCorruptStore   = errors.New("corrupt store")
	ErrIDConflict     = errors.New("event id conflict")
	ErrNotFound       = errors.New("not found")
	ErrIO             = errors.New("experience io failure")
)

// Internal classification errors used by the strict codec before it maps them
// to domain sentinels at the typed decoding boundary.
var (
	errMalformedJSON  = errors.New("malformed json")
	errInvalidRecord  = errors.New("invalid record structure")
	errInvalidEvent   = errors.New("invalid event structure")
	errInvalidPayload = errors.New("invalid event payload")
)
