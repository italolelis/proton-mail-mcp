package drafts

import "github.com/emersion/go-message/mail"

// envelope is everything a Server draft holds besides its marker and body: its sender,
// recipients and subject.
type envelope struct {
	from        *mail.Address
	to, cc, bcc []*mail.Address
	subject     string
}

// newEnvelope parses the recipient lists an agent sent and validates the result.
func newEnvelope(from *mail.Address, to, cc, bcc []string, subject string) (envelope, error) {
	env := envelope{from: from, subject: subject}
	var err error
	if env.to, err = addressList("to", to, 1); err != nil {
		return envelope{}, err
	}
	if env.cc, err = addressList("cc", cc, 0); err != nil {
		return envelope{}, err
	}
	if env.bcc, err = addressList("bcc", bcc, 0); err != nil {
		return envelope{}, err
	}
	return env, env.validate()
}

// validate checks the bounds every Server draft keeps, however its envelope was built.
func (e envelope) validate() error {
	if len(e.to)+len(e.cc)+len(e.bcc) > MaxRecipients {
		return invalid("too many recipients")
	}
	return checkSubject(e.subject)
}
