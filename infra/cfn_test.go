package infra

import (
	"errors"
	"testing"

	"github.com/aws/smithy-go"
)

type stubAPIError struct {
	code    string
	message string
}

func (e *stubAPIError) Error() string                 { return e.code + ": " + e.message }
func (e *stubAPIError) ErrorCode() string             { return e.code }
func (e *stubAPIError) ErrorMessage() string          { return e.message }
func (e *stubAPIError) ErrorFault() smithy.ErrorFault { return smithy.FaultUnknown }

func TestIsStackNotFound(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil is not-not-found", nil, false},
		{
			name: "smithy APIError with 'does not exist'",
			err:  &stubAPIError{code: "ValidationError", message: "Stack with id dfbench-foo does not exist"},
			want: true,
		},
		{
			name: "smithy APIError with unrelated message",
			err:  &stubAPIError{code: "ExpiredToken", message: "The security token included in the request is expired"},
			want: false,
		},
		{
			name: "plain error whose string contains 'does not exist'",
			err:  errors.New("waiter state transitioned to Failure: stack dfbench-foo does not exist"),
			want: true,
		},
		{
			name: "plain error with unrelated message",
			err:  errors.New("read tcp: connection reset by peer"),
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := isStackNotFound(tc.err)
			if got != tc.want {
				t.Fatalf("isStackNotFound(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestClassifyStackDeleteResult(t *testing.T) {
	notFound := errors.New("stack dfbench-x does not exist")
	realAPI := &stubAPIError{code: "ExpiredToken", message: "The security token included in the request is expired"}
	netErr := errors.New("waiter state transitioned to Failure: connection reset by peer")

	cases := []struct {
		name      string
		deleteErr error
		waitErr   error
		wantErr   bool
		substr    string
	}{
		{name: "both nil", deleteErr: nil, waitErr: nil, wantErr: false},
		{name: "delete not found, wait nil", deleteErr: notFound, waitErr: nil, wantErr: false},
		{name: "delete nil, wait not found", deleteErr: nil, waitErr: notFound, wantErr: false},
		{name: "both not found (double idempotent)", deleteErr: notFound, waitErr: notFound, wantErr: false},
		{
			name:      "delete fails with expired SSO",
			deleteErr: realAPI,
			waitErr:   nil,
			wantErr:   true,
			substr:    "delete stack dfbench-x",
		},
		{
			name:      "wait fails with network error",
			deleteErr: nil,
			waitErr:   netErr,
			wantErr:   true,
			substr:    "wait for stack dfbench-x deletion",
		},
		{
			name:      "wait fails AFTER a benign not-found delete",
			deleteErr: notFound,
			waitErr:   netErr,
			wantErr:   true,
			substr:    "wait for stack dfbench-x deletion",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyStackDeleteResult("dfbench-x", tc.deleteErr, tc.waitErr)
			if tc.wantErr && got == nil {
				t.Fatalf("expected error, got nil")
			}
			if !tc.wantErr && got != nil {
				t.Fatalf("expected nil, got %v", got)
			}
			if tc.wantErr && tc.substr != "" && !containsSubstr(got.Error(), tc.substr) {
				t.Fatalf("error %q missing expected substring %q", got.Error(), tc.substr)
			}
		})
	}
}

func containsSubstr(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}
