package rpc

import (
	"errors"
	"fmt"

	pkgerrors "github.com/oekit/pkg/errors"

	kubuddy "github.com/yi-nology/kubuddy-sdk/go"
)

// KuBuddy's TTHeader business codes. Other eKit codes are not reclassified.
const (
	CodeInvalidArgument = 40001
	CodeUnauthorized    = 40101
	CodeForbidden       = 40301
	CodeNotFound        = 40401
	CodeInternal        = 50001
)

// Code returns the business code of a wrapped Kitex error, or zero if absent.
func Code(err error) int {
	if be, ok := errors.AsType[*pkgerrors.BizError](err); ok && be != nil {
		return be.BizCode
	}
	return 0
}

// Classify maps RPC business errors to the same errors.Is categories as REST.
// The original error remains available via errors.As. Non-business errors,
// including context cancellation, pass through unchanged.
func Classify(err error) error {
	var category error
	switch Code(err) {
	case CodeInvalidArgument:
		category = kubuddy.ErrBadRequest
	case CodeUnauthorized:
		category = kubuddy.ErrUnauthorized
	case CodeForbidden:
		category = kubuddy.ErrForbidden
	case CodeNotFound:
		category = kubuddy.ErrNotFound
	case CodeInternal:
		category = kubuddy.ErrServer
	default:
		return err
	}
	if errors.Is(err, category) {
		return err
	}
	return &statusError{category: category, cause: err}
}

type statusError struct {
	category, cause error
}

func (e *statusError) Error() string {
	return fmt.Sprintf("rpc: %v (code %d)", e.category, Code(e.cause))
}
func (e *statusError) Unwrap() error        { return e.cause }
func (e *statusError) Is(target error) bool { return e.category == target }
