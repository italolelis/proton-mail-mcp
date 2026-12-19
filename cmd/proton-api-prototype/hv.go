package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/ProtonMail/go-proton-api"
)

// humanVerification returns the challenge carried by a Proton code 9001 error, or nil for any other error.
func humanVerification(err error) (*proton.APIHVDetails, error) {
	var apiErr *proton.APIError
	if !errors.As(err, &apiErr) || !apiErr.IsHVError() {
		return nil, nil
	}
	details, detailsErr := apiErr.GetHVDetails()
	if detailsErr != nil {
		return nil, fmt.Errorf("read human verification details: %w", detailsErr)
	}
	return details, nil
}

// verificationURL formats the browser challenge the same way Bridge v3.27.2 does (internal/hv.FormatHvURL).
func verificationURL(details *proton.APIHVDetails) string {
	return fmt.Sprintf("https://verify.proton.me/?methods=%s&token=%s", strings.Join(details.Methods, ","), details.Token)
}

// maxVerificationAttempts bounds how many challenges the owner is asked to complete in one login.
const maxVerificationAttempts = 3

// retryOnHumanVerification runs attempt without a token. Each time Proton answers with a human
// verification challenge, it shows the challenge URL, waits for ENTER and runs attempt again with
// that challenge's token, as Bridge's CLI does.
func retryOnHumanVerification(out io.Writer, input *bufio.Reader, attempt func(*proton.APIHVDetails) error) error {
	err := attempt(nil)
	for range maxVerificationAttempts {
		details, detailsErr := humanVerification(err)
		if detailsErr != nil {
			return errors.Join(err, detailsErr)
		}
		if details == nil {
			return err
		}
		fmt.Fprintf(out, "\nHuman verification requested (Proton code 9001). Open the URL below in a browser, complete the challenge, then press ENTER.\n\n%s\n\n", verificationURL(details))
		if _, readErr := input.ReadString('\n'); readErr != nil {
			return errors.Join(err, fmt.Errorf("wait for ENTER: %w", readErr))
		}
		err = attempt(details)
	}
	return err
}
