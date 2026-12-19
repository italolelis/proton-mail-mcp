package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ProtonMail/go-proton-api"
)

// hvError builds the error go-proton-api returns for a 9001 response: a wrapped *APIError.
func hvError(details string) error {
	return fmt.Errorf("422 POST /auth/v4: %w", &proton.APIError{
		Status:  422,
		Code:    proton.HumanVerificationRequired,
		Message: "Human verification required",
		Details: proton.ErrDetails(details),
	})
}

func TestHumanVerificationURLMatchesBridge(t *testing.T) {
	details, err := humanVerification(hvError(`{"HumanVerificationMethods":["captcha","email"],"HumanVerificationToken":"tok123"}`))
	if err != nil {
		t.Fatal(err)
	}
	got := verificationURL(details)
	want := "https://verify.proton.me/?methods=captcha,email&token=tok123"
	if got != want {
		t.Fatalf("URL = %q, want %q", got, want)
	}
}

func TestHumanVerificationIgnoresOtherErrors(t *testing.T) {
	for _, err := range []error{
		nil,
		errors.New("network down"),
		fmt.Errorf("wrapped: %w", &proton.APIError{Status: 422, Code: proton.PasswordWrong}),
	} {
		details, hvErr := humanVerification(err)
		if details != nil || hvErr != nil {
			t.Fatalf("humanVerification(%v) = %v, %v; want nil, nil", err, details, hvErr)
		}
	}
}

func TestHumanVerificationRejectsUnreadableDetails(t *testing.T) {
	if _, err := humanVerification(hvError(`not json`)); err == nil {
		t.Fatal("want an error for unreadable verification details")
	}
}

const challenge = `{"HumanVerificationMethods":["captcha"],"HumanVerificationToken":"tok123"}`

func TestRetryOnHumanVerificationRetriesWithTheChallengeToken(t *testing.T) {
	var out bytes.Buffer
	var seen []*proton.APIHVDetails
	err := retryOnHumanVerification(&out, bufio.NewReader(strings.NewReader("\n")), func(hv *proton.APIHVDetails) error {
		seen = append(seen, hv)
		if hv == nil {
			return hvError(challenge)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || seen[0] != nil || seen[1] == nil || seen[1].Token != "tok123" {
		t.Fatalf("attempts saw %+v; want nil then token tok123", seen)
	}
	if !strings.Contains(out.String(), "https://verify.proton.me/?methods=captcha&token=tok123") {
		t.Fatalf("output %q does not show the verification URL", out.String())
	}
}

func TestRetryOnHumanVerificationReturnsOtherErrorsWithoutPrompting(t *testing.T) {
	var out bytes.Buffer
	calls := 0
	wrong := errors.New("SRP login: wrong password")
	err := retryOnHumanVerification(&out, bufio.NewReader(strings.NewReader("")), func(*proton.APIHVDetails) error {
		calls++
		return wrong
	})
	if !errors.Is(err, wrong) || calls != 1 || out.Len() != 0 {
		t.Fatalf("err=%v calls=%d output=%q; want the error once and no prompt", err, calls, out.String())
	}
}

func TestRetryOnHumanVerificationGivesUpAfterRepeatedChallenges(t *testing.T) {
	calls := 0
	err := retryOnHumanVerification(&bytes.Buffer{}, bufio.NewReader(strings.NewReader(strings.Repeat("\n", 10))), func(*proton.APIHVDetails) error {
		calls++
		return hvError(challenge)
	})
	if details, _ := humanVerification(err); details == nil {
		t.Fatalf("err = %v; want the last human verification error", err)
	}
	// The first attempt plus one retry for each of three answered challenges.
	if calls != 4 {
		t.Fatalf("calls = %d; want 4", calls)
	}
}

func TestRetryOnHumanVerificationStopsWhenInputCloses(t *testing.T) {
	calls := 0
	err := retryOnHumanVerification(&bytes.Buffer{}, bufio.NewReader(strings.NewReader("")), func(*proton.APIHVDetails) error {
		calls++
		return hvError(challenge)
	})
	if err == nil || calls != 1 {
		t.Fatalf("err=%v calls=%d; want an error after one attempt", err, calls)
	}
}
