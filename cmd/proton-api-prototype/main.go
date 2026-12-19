// Throwaway probe for Proton’s live authentication and reply-draft behavior.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ProtonMail/go-proton-api"
	"github.com/go-resty/resty/v2"
	"golang.org/x/term"
)

func main() {
	log.SetFlags(0)
	if err := run(); err != nil {
		var apiErr *proton.APIError
		if errors.As(err, &apiErr) && apiErr.IsHVError() {
			log.Fatalf("Proton still requires human verification (code 9001): %v", err)
		}
		log.Fatal(err)
	}
}

func run() error {
	appVersion := flag.String("app-version", "linux-mail-mcp@0.0.1", "x-pm-appversion sent to Proton")
	statePath := flag.String("state", "", "path to the encrypted prototype session")
	keyPath := flag.String("key", "", "path to a separate file with 32 random bytes")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: go run . [flags] preflight|login|resume|reply")
		flag.PrintDefaults()
	}
	flag.Parse()
	mode := flag.Arg(0)
	if flag.NArg() != 1 || (mode != "preflight" && mode != "login" && mode != "resume" && mode != "reply") {
		flag.Usage()
		return errors.New("choose one command")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	manager := proton.New(proton.WithAppVersion(*appVersion), proton.WithRetryCount(0))
	defer manager.Close()
	manager.AddPreRequestHook(func(_ *resty.Client, req *resty.Request) error {
		if req.URL == "/auth/v4/info" || req.URL == "/auth/v4/refresh" {
			fmt.Printf("%s x-pm-appversion=%q\n", req.URL, req.Header.Get("x-pm-appversion"))
		}
		return nil
	})

	if mode == "preflight" {
		info, err := manager.AuthInfo(ctx, proton.AuthInfoReq{})
		var apiErr *proton.APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized {
			fmt.Printf("Auth info without a guest session: HTTP=%d ProtonCode=%d\n", apiErr.Status, apiErr.Code)
			if err := addGuestSession(ctx, manager, *appVersion); err != nil {
				return err
			}
			info, err = manager.AuthInfo(ctx, proton.AuthInfoReq{})
		}
		if errors.As(err, &apiErr) && apiErr.Code == proton.InvalidValue {
			fmt.Println("Auth info endpoint reached; empty input rejected as expected (Proton code 2001)")
			return nil
		}
		if err != nil {
			return err
		}
		if info.SRPSession == "" || info.ServerEphemeral == "" {
			return errors.New("auth info returned no SRP parameters")
		}
		fmt.Println("Auth info returned SRP parameters for an empty login name")
		return nil
	}
	if *statePath == "" || *keyPath == "" {
		return errors.New("provide -state and -key")
	}
	state, err := openSession(*statePath, *keyPath)
	if err != nil {
		return err
	}

	input := bufio.NewReader(os.Stdin)
	if mode == "login" {
		if err := addGuestSession(ctx, manager, *appVersion); err != nil {
			return err
		}
		return login(ctx, manager, state, input)
	}
	client, err := state.resume(ctx, manager)
	if err != nil {
		return err
	}
	defer client.Close()
	user, err := client.GetUser(ctx)
	if err != nil {
		return fmt.Errorf("get user after refresh: %w", err)
	}
	userKeys, err := user.Keys.Unlock(state.KeyPassphrase, nil)
	if err != nil {
		return fmt.Errorf("unlock user keys after refresh: %w", err)
	}
	fmt.Println("Mailbox keys unlocked after restart using the stored derived passphrase")
	if mode == "reply" {
		err = reply(ctx, client, state.KeyPassphrase, userKeys, input)
	}
	return errors.Join(err, state.refreshSaveError)
}

func addGuestSession(ctx context.Context, manager *proton.Manager, appVersion string) error {
	// This library revision handles SRP but exposes no method to start a guest session.
	var guest struct {
		Code        proton.Code
		Error       string
		UID         string
		AccessToken string
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, proton.DefaultHostURL+"/auth/v4/sessions", strings.NewReader("{}"))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-pm-appversion", appVersion)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("start guest session: %w", err)
	}
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(&guest); err != nil {
		return fmt.Errorf("decode guest session (HTTP %d): %w", res.StatusCode, err)
	}
	fmt.Printf("/auth/v4/sessions x-pm-appversion=%q HTTP=%d ProtonCode=%d\n", req.Header.Get("x-pm-appversion"), res.StatusCode, guest.Code)
	if guest.Code != proton.SuccessCode || guest.UID == "" || guest.AccessToken == "" {
		return fmt.Errorf("start guest session: %w", &proton.APIError{Status: res.StatusCode, Code: guest.Code, Message: guest.Error})
	}
	manager.AddPreRequestHook(func(_ *resty.Client, req *resty.Request) error {
		if req.URL == "/auth/v4/info" || req.URL == "/auth/v4" {
			req.SetHeader("x-pm-uid", guest.UID).SetAuthToken(guest.AccessToken)
		}
		return nil
	})
	return nil
}

func login(ctx context.Context, manager *proton.Manager, state *session, input *bufio.Reader) error {
	if _, err := os.Stat(state.path); !errors.Is(err, os.ErrNotExist) {
		return errors.New("choose a fresh state path for login")
	}
	username, err := prompt(input, "Proton login", false)
	if err != nil {
		return err
	}
	password, err := prompt(input, "Account password", true)
	if err != nil {
		return err
	}
	defer clear(password)

	// Proton may challenge the SRP step or the first user request. Either way the whole
	// login is repeated with the challenge token, as Bridge's CLI does.
	var (
		client *proton.Client
		auth   proton.Auth
		user   proton.User
	)
	defer func() {
		if client != nil {
			client.Close()
		}
	}()
	err = retryOnHumanVerification(os.Stderr, input, func(hv *proton.APIHVDetails) error {
		if client != nil {
			client.Close()
			client = nil
		}
		next, nextAuth, err := manager.NewClientWithLoginWithHVToken(ctx, string(username), password, hv)
		if err != nil {
			return fmt.Errorf("SRP login: %w", err)
		}
		client, auth = next, nextAuth
		client.AddAuthHandler(func(updated proton.Auth) { auth = updated })
		fmt.Printf("SRP login accepted; human verification token sent=%t, password mode=%d, 2FA mode=%d\n", hv != nil, auth.PasswordMode, auth.TwoFA.Enabled)

		if auth.TwoFA.Enabled&proton.HasTOTP != 0 {
			code, err := prompt(input, "Current TOTP code", true)
			if err != nil {
				return err
			}
			if err := client.Auth2FA(ctx, proton.Auth2FAReq{TwoFactorCode: string(code)}); err != nil {
				return fmt.Errorf("TOTP: %w", err)
			}
			fmt.Println("TOTP accepted")
		} else if auth.TwoFA.Enabled != 0 {
			return errors.New("this account requires a second factor other than TOTP")
		}

		user, err = client.GetUserWithHV(ctx, hv)
		if err != nil {
			return fmt.Errorf("get user: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}

	mailboxPassword := password
	if auth.PasswordMode == proton.TwoPasswordMode {
		mailboxPassword, err = prompt(input, "Mailbox password", true)
		if err != nil {
			return err
		}
		defer clear(mailboxPassword)
	}
	salts, err := client.GetSalts(ctx)
	if err != nil {
		return fmt.Errorf("get key salts: %w", err)
	}
	for _, key := range user.Keys {
		if key.Primary {
			state.KeyPassphrase, err = salts.SaltForKey(mailboxPassword, key.ID)
			break
		}
	}
	if err != nil {
		return fmt.Errorf("derive primary key passphrase: %w", err)
	}
	if len(state.KeyPassphrase) == 0 {
		return errors.New("no usable derived key passphrase")
	}
	if _, err := user.Keys.Unlock(state.KeyPassphrase, nil); err != nil {
		return fmt.Errorf("unlock user keys: %w", err)
	}
	fmt.Println("Mailbox keys unlocked; saving UID, refresh token, and derived key passphrase")
	return state.save(auth)
}

func prompt(input *bufio.Reader, label string, secret bool) ([]byte, error) {
	fmt.Fprintf(os.Stderr, "%s: ", label)
	if fd := int(os.Stdin.Fd()); secret && term.IsTerminal(fd) {
		value, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		return value, err
	}
	line, err := input.ReadBytes('\n')
	return []byte(strings.TrimRight(string(line), "\r\n")), err
}
