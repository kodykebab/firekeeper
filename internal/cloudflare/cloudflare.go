// Package cloudflare changes the tunnels and the DNS names in the Cloudflare account of the user.
package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// URL is the address of the public API.
const URL = "https://api.cloudflare.com/client/v4"

const (
	callTimeout     = 15 * time.Second
	maximumAnswer   = 4 << 20
	entriesOfPage   = 50
	maximumPages    = 40
	recordComment   = "Managed by Firekeeper"
	tunnelNameSpace = ".cfargotunnel.com"
)

// ErrKey means that Cloudflare does not accept the API key for this call.
var ErrKey = errors.New("Cloudflare refuses the API key")

// Account calls the API with a key of the user.
type Account struct {
	URL string
	Key string
}

// Zone is a domain of the account.
type Zone struct {
	ID      string
	Name    string
	Account struct{ ID string }
}

// Record is a DNS name that leads to a tunnel.
type Record struct{ ID, Name, Content string }

// Zones returns the domains that the key may see.
func (a Account) Zones(ctx context.Context) ([]Zone, error) {
	return pages[Zone](ctx, a, "/zones", url.Values{})
}

// OpenTunnel returns the tunnel with this name and its token. It creates the tunnel only when there is none, so a second
// call after a crash is safe. All requests of the tunnel go to the origin.
func (a Account) OpenTunnel(ctx context.Context, accountID, name, origin string) (id, token string, err error) {
	type tunnel struct {
		ID, Name  string
		DeletedAt *time.Time `json:"deleted_at"`
	}
	tunnels, err := pages[tunnel](ctx, a, tunnelPath(accountID, ""), url.Values{"name": {name}, "is_deleted": {"false"}})
	if err != nil {
		return "", "", err
	}
	for _, found := range tunnels {
		if found.Name == name && found.DeletedAt == nil {
			id = found.ID
		}
	}
	if id == "" {
		var created tunnel
		if err := a.call(ctx, http.MethodPost, tunnelPath(accountID, ""), map[string]any{"name": name, "config_src": "cloudflare"}, &created); err != nil {
			return "", "", err
		}
		id = created.ID
	}
	configuration := map[string]any{"config": map[string]any{"ingress": []any{map[string]any{"service": origin}}}}
	if err := a.call(ctx, http.MethodPut, tunnelPath(accountID, id)+"/configurations", configuration, nil); err != nil {
		return "", "", err
	}
	return id, token, a.call(ctx, http.MethodGet, tunnelPath(accountID, id)+"/token", nil, &token)
}

// TunnelOnline reports whether a cloudflared is connected.
func (a Account) TunnelOnline(ctx context.Context, accountID, id string) (bool, error) {
	var tunnel struct{ Status string }
	err := a.call(ctx, http.MethodGet, tunnelPath(accountID, id), nil, &tunnel)
	return tunnel.Status == "healthy" || tunnel.Status == "degraded", err
}

// DeleteTunnel also ends the open connections. The tunnel may already be gone.
func (a Account) DeleteTunnel(ctx context.Context, accountID, id string) error {
	err := a.call(ctx, http.MethodDelete, tunnelPath(accountID, id)+"?cascade=true", nil, nil)
	if isMissing(err) {
		return nil
	}
	return err
}

// Records returns the names of a zone that lead to the tunnel. No other record belongs to Firekeeper.
func (a Account) Records(ctx context.Context, zoneID, tunnelID string) ([]Record, error) {
	content := tunnelID + tunnelNameSpace
	records, err := pages[Record](ctx, a, "/zones/"+url.PathEscape(zoneID)+"/dns_records", url.Values{"type": {"CNAME"}, "content": {content}})
	// Firekeeper deletes records of this list, so it does not trust the filter of the API.
	return slices.DeleteFunc(records, func(record Record) bool { return record.Content != content }), err
}

// AddRecord leads a name to the tunnel. Cloudflare refuses a name that already has a record.
func (a Account) AddRecord(ctx context.Context, zoneID, name, tunnelID string) error {
	record := map[string]any{"type": "CNAME", "name": name, "content": tunnelID + tunnelNameSpace, "proxied": true, "comment": recordComment}
	return a.call(ctx, http.MethodPost, "/zones/"+url.PathEscape(zoneID)+"/dns_records", record, nil)
}

// RemoveRecord deletes one record. It may already be gone.
func (a Account) RemoveRecord(ctx context.Context, zoneID, id string) error {
	err := a.call(ctx, http.MethodDelete, "/zones/"+url.PathEscape(zoneID)+"/dns_records/"+url.PathEscape(id), nil, nil)
	if isMissing(err) {
		return nil
	}
	return err
}

func tunnelPath(accountID, id string) string {
	path := "/accounts/" + url.PathEscape(accountID) + "/cfd_tunnel"
	if id != "" {
		path += "/" + url.PathEscape(id)
	}
	return path
}

func pages[T any](ctx context.Context, a Account, path string, query url.Values) (all []T, err error) {
	query.Set("per_page", strconv.Itoa(entriesOfPage))
	for page := 1; page <= maximumPages; page++ {
		query.Set("page", strconv.Itoa(page))
		var entries []T
		if err := a.call(ctx, http.MethodGet, path+"?"+query.Encode(), nil, &entries); err != nil {
			return nil, err
		}
		all = append(all, entries...)
		if len(entries) < entriesOfPage {
			return all, nil
		}
	}
	return nil, fmt.Errorf("Cloudflare lists more than %d entries", maximumPages*entriesOfPage)
}

// answerError is a refusal of Cloudflare.
type answerError struct {
	status int
	text   string
}

func (e *answerError) Error() string { return "Cloudflare answers: " + e.text }

func (e *answerError) Is(target error) bool {
	return target == ErrKey && (e.status == http.StatusUnauthorized || e.status == http.StatusForbidden)
}

func isMissing(err error) bool {
	var answer *answerError
	return errors.As(err, &answer) && answer.status == http.StatusNotFound
}

func (a Account) call(ctx context.Context, method, path string, body, result any) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var content io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		content = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, a.URL+path, content)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+a.Key)
	request.Header.Set("Content-Type", "application/json")
	// The key goes only to the address of the API.
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("Cloudflare does not answer: %w", err)
	}
	defer response.Body.Close()
	var answer struct {
		Success bool
		Errors  []struct{ Message string }
		Result  json.RawMessage
	}
	decoded := json.NewDecoder(io.LimitReader(response.Body, maximumAnswer)).Decode(&answer)
	if response.StatusCode/100 != 2 || decoded != nil || !answer.Success {
		var texts []string
		for _, problem := range answer.Errors {
			texts = append(texts, problem.Message)
		}
		if len(texts) == 0 {
			texts = []string{response.Status}
		}
		return &answerError{response.StatusCode, strings.Join(texts, ", ")}
	}
	if result == nil {
		return nil
	}
	return json.Unmarshal(answer.Result, result)
}
