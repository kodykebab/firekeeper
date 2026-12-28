package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/catalog"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/wire"
)

const (
	catalogInterval     = 24 * time.Hour
	catalogTimeout      = 30 * time.Second
	maximumArchiveBytes = 8 << 20
	maximumCatalogs     = 20
)

// apps returns the apps of all catalogs. The ones of Firekeeper come first.
func (c *Controller) apps() ([]catalog.App, error) {
	apps, err := catalog.Apps()
	return slices.Concat(apps, *c.community.Load()), err
}

// loadCatalogs reads the catalogs again after a change.
func (c *Controller) loadCatalogs(ctx context.Context) error {
	c.catalogsLoad.Lock()
	defer c.catalogsLoad.Unlock()
	community := []catalog.App{}
	err := c.store.Read(ctx, func(tx *store.Tx) error {
		saved, err := tx.Catalogs()
		if err != nil {
			return err
		}
		for _, one := range saved {
			apps, err := appsOf(one)
			if err != nil {
				// Another version of Firekeeper can have other rules.
				c.log.Error("cannot use a catalog", "catalog", one.Name, "error", err)
				continue
			}
			community = append(community, apps...)
		}
		return nil
	})
	if err == nil {
		c.community.Store(&community)
	}
	return err
}

func appsOf(saved store.Catalog) ([]catalog.App, error) {
	var definitions catalog.Definitions
	if err := json.Unmarshal([]byte(saved.Content), &definitions); err != nil {
		return nil, err
	}
	return catalog.Community(saved.Name, definitions)
}

// refreshCatalogs downloads each catalog once a day. A new version of an app changes nothing until the user updates it.
func (c *Controller) refreshCatalogs(ctx context.Context) {
	pass := time.NewTicker(time.Hour)
	defer pass.Stop()
	for {
		if err := c.refreshOldCatalogs(ctx); err != nil && ctx.Err() == nil {
			c.log.Error("cannot refresh the catalogs", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-pass.C:
		}
	}
}

func (c *Controller) refreshOldCatalogs(ctx context.Context) error {
	var saved []store.Catalog
	err := c.store.Read(ctx, func(tx *store.Tx) (err error) {
		saved, err = tx.Catalogs()
		return err
	})
	if err != nil {
		return err
	}
	var problems []error
	for _, old := range saved {
		if time.Since(old.TriedAt) < catalogInterval {
			continue
		}
		content, err := c.download(ctx, old.Name, old.URL)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		problems = append(problems, c.saveRefresh(ctx, old, content, err))
	}
	return errors.Join(append(problems, c.loadCatalogs(ctx))...)
}

func (c *Controller) saveRefresh(ctx context.Context, old store.Catalog, content string, problem error) error {
	return c.store.Write(ctx, actorController, func(tx *store.Tx) error {
		saved, err := tx.Catalogs()
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(saved, func(now store.Catalog) bool { return now.Name == old.Name && now.URL == old.URL }) {
			return nil // the user changed it during the download
		}
		if problem == nil {
			return tx.SaveCatalog(old.Name, old.URL, content)
		}
		if old.Problem == "" {
			event := store.Event{Kind: "catalog.failed", Severity: store.SeverityWarning, Message: "cannot refresh the catalog " + old.Name + ": " + problem.Error()}
			if err := tx.AddEvent(event); err != nil {
				return err
			}
		}
		return tx.SaveCatalogProblem(old.Name, problem.Error())
	})
}

// download returns the content of a catalog whose apps all keep the rules.
func (c *Controller) download(ctx context.Context, name, address string) (content string, err error) {
	ctx, cancel := context.WithTimeout(ctx, catalogTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return "", errors.New("the address is not valid")
	}
	client := http.Client{CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if next.URL.Scheme != "https" || len(via) >= 5 {
			return errors.New("the server sends the download to an address without https, or too often to another one")
		}
		return nil
	}}
	if c.configuration.CatalogClient != nil {
		client.Transport = c.configuration.CatalogClient.Transport
	}
	response, err := client.Do(request)
	if err != nil {
		// The error of the client has the whole URL, which can hold a token.
		if failed, ok := errors.AsType[*url.Error](err); ok {
			err = failed.Err
		}
		return "", fmt.Errorf("cannot download from %s: %w", request.URL.Host, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s answered with the status %d", request.URL.Host, response.StatusCode)
	}
	definitions, err := catalog.Unpack(http.MaxBytesReader(nil, response.Body, maximumArchiveBytes))
	if err != nil {
		return "", err
	}
	if _, err := catalog.Community(name, definitions); err != nil {
		return "", err
	}
	encoded, err := json.Marshal(definitions)
	return string(encoded), err
}

func (s catalogService) ListCatalogs(ctx context.Context, _ *connect.Request[pb.ListCatalogsRequest]) (*connect.Response[pb.ListCatalogsResponse], error) {
	response := &pb.ListCatalogsResponse{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		saved, err := tx.Catalogs()
		for _, one := range saved {
			message := &pb.Catalog{Name: one.Name, Url: one.URL, TriedAt: wire.FromTime(one.TriedAt), Problem: one.Problem}
			if apps, err := appsOf(one); err != nil {
				message.Problem = err.Error()
			} else {
				message.Apps = int32(len(apps))
			}
			response.Catalogs = append(response.Catalogs, message)
		}
		return err
	})
	return connect.NewResponse(response), err
}

func (s catalogService) SetCatalog(ctx context.Context, request *connect.Request[pb.SetCatalogRequest]) (*connect.Response[pb.SetCatalogResponse], error) {
	name, address, response := request.Msg.GetName(), request.Msg.GetUrl(), &pb.SetCatalogResponse{}
	if !targetName.MatchString(name) {
		return nil, invalid("the name of a catalog has 1 to 32 lowercase letters, digits or hyphens")
	}
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return nil, invalid("a catalog needs an address that starts with https://, without a user or a password")
	}
	content, err := s.download(ctx, name, address)
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	err = s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		saved, err := tx.Catalogs()
		if err != nil {
			return nil, err
		}
		if len(saved) >= maximumCatalogs && !slices.ContainsFunc(saved, func(other store.Catalog) bool { return other.Name == name }) {
			return nil, invalid("there can be %d catalogs", maximumCatalogs)
		}
		if err := tx.SaveCatalog(name, address, content); err != nil {
			return nil, err
		}
		return nil, tx.AddEvent(store.Event{Kind: "catalog.set", Message: "uses the apps of the catalog " + name + " from " + parsed.Host})
	})
	return connect.NewResponse(response), errors.Join(err, s.loadCatalogs(ctx))
}

func (s catalogService) RemoveCatalog(ctx context.Context, request *connect.Request[pb.RemoveCatalogRequest]) (*connect.Response[pb.RemoveCatalogResponse], error) {
	name, response := request.Msg.GetName(), &pb.RemoveCatalogResponse{}
	err := s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		if err := tx.RemoveCatalog(name); err != nil {
			return nil, err
		}
		return nil, tx.AddEvent(store.Event{Kind: "catalog.removed", Message: "removed the catalog " + name + ". Its installed apps stay"})
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(response), s.loadCatalogs(ctx)
}
