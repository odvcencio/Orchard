package apperr

import "fmt"

// Code classifies application errors for HTTP mapping.
type Code int

const (
	NotFound            Code = iota // 404
	Forbidden                       // 403
	Conflict                        // 409
	BadRequest                      // 400
	Internal                        // 500
	Unauthorized                    // 401
	UnprocessableEntity             // 422
)

// Error is a structured application error.
type Error struct {
	Code    Code
	Message string // safe for API response
	Cause   error  // wrapped original, for logging
}

func (e *Error) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s: %v", e.Message, e.Cause)
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Cause }

// New creates a structured error.
func New(code Code, msg string, cause error) *Error {
	return &Error{Code: code, Message: msg, Cause: cause}
}

// Newf creates a structured error with formatted message.
func Newf(code Code, cause error, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Cause: cause}
}

var httpStatusMap = map[Code]int{
	NotFound:            404,
	Forbidden:           403,
	Conflict:            409,
	BadRequest:          400,
	Internal:            500,
	Unauthorized:        401,
	UnprocessableEntity: 422,
}

// HTTPStatus maps an error code to an HTTP status.
func HTTPStatus(code Code) int {
	if s, ok := httpStatusMap[code]; ok {
		return s
	}
	return 500
}
