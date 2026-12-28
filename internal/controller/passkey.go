package controller

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	"github.com/kodykebab/firekeeper/internal/identity"
)

const (
	passkeyPath = "/passkey/"
	// joinPath is a screen of the UI. The secret follows after a #, so the browser never sends it as a part of the URL.
	joinPath           = "/join#"
	maximumPasskeyBody = 64 << 10
	maximumNameLength  = 64
)

var errPasskey = errors.New("this passkey does not work here")

// ceremony is a passkey step that waits for the browser.
type ceremony struct {
	data webauthn.SessionData
	// These values belong to a new device.
	secret []byte
	name   string
	key    identity.Key
}

type passkeyRequest struct {
	Secret     string
	Name       string
	Ceremony   string
	Credential json.RawMessage
}

type passkeyOptions struct {
	Ceremony string `json:"ceremony"`
	Options  any    `json:"options"`
}

// signedIn tells the browser whether an admin must still approve its device.
type signedIn struct {
	Approved    bool   `json:"approved"`
	Fingerprint string `json:"fingerprint"`
}

func joinLink(host string, secret []byte) string {
	return "https://" + host + joinPath + base64.RawURLEncoding.EncodeToString(secret)
}

// servePasskey runs one step of a sign-in or of a new passkey.
func (s *browserServer) servePasskey(writer http.ResponseWriter, request *http.Request, host, step string) {
	party, err := webauthn.New(&webauthn.Config{RPID: host, RPDisplayName: "Firekeeper", RPOrigins: []string{"https://" + host}})
	if err != nil {
		s.log.Error("cannot use passkeys", "host", host, "error", err)
		http.Error(writer, errInternal.Error(), http.StatusInternalServerError)
		return
	}
	var given passkeyRequest
	if err := json.NewDecoder(http.MaxBytesReader(writer, request.Body, maximumPasskeyBody)).Decode(&given); err != nil {
		http.Error(writer, "the request is not valid", http.StatusBadRequest)
		return
	}
	var reply any
	switch step {
	case "new-options":
		reply, err = s.newPasskeyOptions(request.Context(), party, given)
	case "new":
		reply, err = s.newPasskey(request.Context(), writer, party, given)
	case "sign-in-options":
		reply, err = s.signInOptions(party)
	case "sign-in":
		reply, err = s.signIn(request.Context(), writer, party, given)
	case "sign-out":
		s.closeSession(writer, request)
	default:
		http.NotFound(writer, request)
		return
	}
	switch {
	case errors.Is(err, store.ErrInvitation), errors.Is(err, store.ErrInvalid), errors.Is(err, errPasskey):
		http.Error(writer, err.Error(), http.StatusForbidden)
	case err != nil:
		s.log.Error("a passkey step failed", "step", step, "error", err)
		http.Error(writer, errInternal.Error(), http.StatusInternalServerError)
	default:
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(writer).Encode(reply)
	}
}

func (s *browserServer) newPasskeyOptions(ctx context.Context, party *webauthn.WebAuthn, given passkeyRequest) (any, error) {
	if given.Name == "" || len(given.Name) > maximumNameLength {
		return nil, invalid("the device needs a name of at most %d bytes", maximumNameLength)
	}
	secret, err := base64.RawURLEncoding.DecodeString(given.Secret)
	if err != nil {
		return nil, store.ErrInvitation
	}
	// A phone cannot take back a passkey, so check the invitation before the phone makes one.
	if err := s.store.Read(ctx, func(tx *store.Tx) error { return tx.CheckDeviceInvite(secret) }); err != nil {
		return nil, err
	}
	key, err := identity.NewKey()
	if err != nil {
		return nil, err
	}
	options, data, err := party.BeginRegistration(passkeyUser{name: given.Name, key: key.Public()}, webauthn.WithAuthenticatorSelection(
		protocol.AuthenticatorSelection{ResidentKey: protocol.ResidentKeyRequirementRequired, UserVerification: protocol.VerificationRequired}))
	if err != nil {
		return nil, err
	}
	token, err := s.ceremonies.add(ceremony{data: *data, secret: secret, name: given.Name, key: key})
	return passkeyOptions{token, options.Response}, err
}

func (s *browserServer) newPasskey(ctx context.Context, writer http.ResponseWriter, party *webauthn.WebAuthn, given passkeyRequest) (any, error) {
	waiting, ok := s.ceremonies.take(given.Ceremony)
	if !ok || waiting.secret == nil {
		return nil, errPasskey
	}
	response, err := protocol.ParseCredentialCreationResponseBytes(given.Credential)
	if err != nil {
		return nil, s.refused(err)
	}
	credential, err := party.CreateCredential(passkeyUser{name: waiting.name, key: waiting.key.Public()}, waiting.data, response)
	if err != nil {
		return nil, s.refused(err)
	}
	record, err := json.Marshal(credential)
	if err != nil {
		return nil, err
	}
	private, err := waiting.key.Encode()
	if err != nil {
		return nil, err
	}
	var device store.Device
	err = s.store.Write(ctx, actorController, func(tx *store.Tx) (err error) {
		if device, err = enrollDevice(tx, waiting.secret, waiting.name, waiting.key.Public()); err != nil {
			return err
		}
		return tx.SavePasskey(device.ID, store.Passkey{Credential: record, DeviceKey: s.secrets.seal(passkeyName(device.Key), private)})
	})
	if err != nil {
		return nil, err
	}
	s.fleet.ring()
	return signedIn{device.Approved, device.Key.Fingerprint()}, s.openSession(writer, waiting.key)
}

func (s *browserServer) signInOptions(party *webauthn.WebAuthn) (any, error) {
	options, data, err := party.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, err
	}
	token, err := s.ceremonies.add(ceremony{data: *data})
	return passkeyOptions{token, options.Response}, err
}

func (s *browserServer) signIn(ctx context.Context, writer http.ResponseWriter, party *webauthn.WebAuthn, given passkeyRequest) (any, error) {
	waiting, ok := s.ceremonies.take(given.Ceremony)
	if !ok || waiting.secret != nil {
		return nil, errPasskey
	}
	response, err := protocol.ParseCredentialRequestResponseBytes(given.Credential)
	if err != nil {
		return nil, s.refused(err)
	}
	var device store.Device
	var passkey store.Passkey
	_, credential, err := party.ValidatePasskeyLogin(func(_, handle []byte) (webauthn.User, error) {
		user := passkeyUser{key: handle, credentials: make([]webauthn.Credential, 1)}
		err := s.store.Read(ctx, func(tx *store.Tx) (err error) {
			if device, err = tx.DeviceByKey(handle); err != nil {
				return err
			}
			passkey, err = tx.Passkey(device.ID)
			return err
		})
		if err != nil {
			return nil, err
		}
		return user, json.Unmarshal(passkey.Credential, &user.credentials[0])
	}, waiting.data, response)
	if err != nil {
		return nil, s.refused(err)
	}
	if credential.Authenticator.CloneWarning {
		return nil, s.refused(errors.New("the counter went back, so somebody may have copied the passkey of " + device.Name))
	}
	private, err := s.secrets.open(passkeyName(device.Key), passkey.DeviceKey)
	if err != nil {
		return nil, err
	}
	key, err := identity.ParseKey(private)
	if err != nil {
		return nil, err
	}
	if passkey.Credential, err = json.Marshal(credential); err != nil {
		return nil, err
	}
	err = s.store.Write(ctx, device.Name, func(tx *store.Tx) error {
		if err := tx.SavePasskey(device.ID, passkey); err != nil {
			return err
		}
		return tx.AddEvent(store.Event{Kind: "device.signed_in", Message: device.Name + " signed in with its passkey"})
	})
	if err != nil {
		return nil, err
	}
	s.fleet.ring()
	return signedIn{device.Approved, device.Key.Fingerprint()}, s.openSession(writer, key)
}

// refused keeps the reason in the log, because the caller is a stranger.
func (s *browserServer) refused(err error) error {
	var details *protocol.Error
	if errors.As(err, &details) {
		s.log.Warn("refused a passkey", "error", err, "details", details.DevInfo)
	} else {
		s.log.Warn("refused a passkey", "error", err)
	}
	return errPasskey
}

func passkeyName(key identity.PublicKey) string { return "passkey " + key.Fingerprint() }

// passkeyUser is a device in the words of WebAuthn. The public key of the device is its handle.
type passkeyUser struct {
	name        string
	key         identity.PublicKey
	credentials []webauthn.Credential
}

func (u passkeyUser) WebAuthnID() []byte                         { return u.key }
func (u passkeyUser) WebAuthnName() string                       { return u.name }
func (u passkeyUser) WebAuthnDisplayName() string                { return u.name }
func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.credentials }
