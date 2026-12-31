package connector

import (
	"context"
	"errors"
	"fmt"
)

// Problem is why a whole pass failed. It is worded for a person and is safe to
// store and show: it holds a short code and a message that never carries a
// credential, a URL or a response body.
type Problem struct {
	// Code is one of the problem codes, or CodeNotConnected.
	Code    string
	Message string
}

// Error returns the message. A nil Problem has none: a struct that holds one, such as a
// Result, can be printed.
func (p *Problem) Error() string {
	if p == nil {
		return "<nil>"
	}
	return p.Message
}

// Problemf makes a Problem.
func Problemf(code, format string, args ...any) *Problem {
	return &Problem{Code: code, Message: fmt.Sprintf(format, args...)}
}

// IsProblemCode reports whether code is one of the seven codes a failed pass
// may carry.
func IsProblemCode(code string) bool {
	switch code {
	case CodeCredentialRefused, CodeUnreachable, CodeRateLimited, CodeProviderError,
		CodeTimeout, CodeMissingPermission, CodeNotLicensed:
		return true
	}
	return false
}

// ProblemOf turns any error from a pass into a Problem. An error that is not
// already one is not shown as it is, because it could carry a URL with a token
// in it. Only its kind is.
func ProblemOf(err error) *Problem {
	if err == nil {
		return nil
	}
	var p *Problem
	if errors.As(err, &p) {
		if IsProblemCode(p.Code) || p.Code == CodeNotConnected {
			return p
		}
		return Problemf(CodeProviderError, "%s", p.Message)
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Problem()
	}
	switch {
	case errors.Is(err, ErrBudgetSpent):
		return Problemf(CodeRateLimited, "the pass's request budget is spent")
	case errors.Is(err, context.DeadlineExceeded):
		return Problemf(CodeTimeout, "the pass ran out of time")
	case errors.Is(err, context.Canceled):
		return Problemf(CodeTimeout, "the run was stopped")
	}
	return Problemf(CodeProviderError, "the connector failed for a reason it did not name")
}
