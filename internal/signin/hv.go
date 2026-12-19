package signin

import (
	"context"
	"errors"
	"fmt"
	"strings"

	gpa "github.com/ProtonMail/go-proton-api"
)

// ErrVerificationNotCompleted means Proton asked for human verification and the owner did not
// complete it: the owner ended the input instead of pressing ENTER, or kept pressing ENTER
// without solving the challenge.
var ErrVerificationNotCompleted = errors.New("human verification was not completed; run sign-in again and solve the challenge in a browser before pressing ENTER")

// maxVerificationAttempts bounds how many challenges the owner is shown in one sign-in.
const maxVerificationAttempts = 3

// retryOnHumanVerification runs attempt without a token. Each time Proton answers with a human
// verification challenge (code 9001), it shows the challenge's URL, waits for ENTER and runs
// attempt again with the challenge's token, as Bridge's CLI does.
func retryOnHumanVerification(ctx context.Context, p *prompter, attempt func(*gpa.APIHVDetails) error) error {
	err := attempt(nil)
	for range maxVerificationAttempts {
		details, detailsErr := humanVerification(err)
		if detailsErr != nil {
			return errors.Join(err, detailsErr)
		}
		if details == nil {
			return err
		}
		fmt.Fprintf(p.out, "\nProton asks for human verification. Open this URL in a browser, solve the challenge, then come back here.\n\n  %s\n\n", verificationURL(details))
		if _, err := p.ask(ctx, "Press ENTER once the challenge is solved"); err != nil {
			return ErrVerificationNotCompleted
		}
		err = attempt(details)
	}
	if details, _ := humanVerification(err); details != nil {
		return ErrVerificationNotCompleted
	}
	return err
}

// humanVerification returns the challenge a Proton code 9001 error carries, or nil for any
// other error.
func humanVerification(err error) (*gpa.APIHVDetails, error) {
	var apiErr *gpa.APIError
	if !errors.As(err, &apiErr) || !apiErr.IsHVError() {
		return nil, nil
	}
	details, err := apiErr.GetHVDetails()
	if err != nil {
		return nil, fmt.Errorf("read the human verification challenge: %w", err)
	}
	return details, nil
}

// verificationURL is the challenge's page, formatted as Bridge v3.27.2 does
// (internal/hv.FormatHvURL).
func verificationURL(details *gpa.APIHVDetails) string {
	return fmt.Sprintf("https://verify.proton.me/?methods=%s&token=%s", strings.Join(details.Methods, ","), details.Token)
}
