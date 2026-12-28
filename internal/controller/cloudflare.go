package controller

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kodykebab/firekeeper/internal/cloudflare"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	cloudflareInterval = 30 * time.Second
	cloudflareTimeout  = time.Minute
	// Names of these values in the secret box. A user cannot give a secret such a name.
	apiKeyName      = "cloudflare/api-key"
	tunnelTokenName = "cloudflare/tunnel-token"
)

// publicNames keeps the account of the user equal to the public hosts of the workloads.
type publicNames struct {
	// url is the address of the API of Cloudflare.
	url string
	// mutex keeps a connect and a pass of the loop apart.
	mutex sync.Mutex
	// status is the result of the last pass. It is nil before the first one.
	status atomic.Pointer[pb.Cloudflare]
}

// wantedNames is what the database asks for. Its tunnel is empty while Cloudflare is not connected.
type wantedNames struct {
	tunnel store.Cloudflare
	hosts  []string
}

func (c *Controller) wantedNames(ctx context.Context) (wanted wantedNames, err error) {
	err = c.store.Read(ctx, func(tx *store.Tx) error {
		if wanted.tunnel, err = tx.Cloudflare(); err != nil {
			return err
		}
		workloads, err := tx.Workloads("")
		for _, workload := range workloads {
			if route := workload.Intent.Route; route != nil && route.PublicHost != "" && workload.Intent.Desired != model.DesiredRemoved {
				wanted.hosts = append(wanted.hosts, route.PublicHost)
			}
		}
		slices.Sort(wanted.hosts)
		return err
	})
	if errors.Is(err, store.ErrNotFound) {
		return wantedNames{}, nil
	}
	return wanted, err
}

// keepPublicNames repeats each pass, because somebody can change the account at any time.
func (c *Controller) keepPublicNames(ctx context.Context) {
	var last wantedNames
	var lastPass time.Time
	for {
		changed := c.fleet.changed()
		if wanted, err := c.wantedNames(ctx); err != nil {
			c.log.Error("cannot read the public names", "error", err)
		} else if time.Since(lastPass) >= cloudflareInterval || !reflect.DeepEqual(wanted, last) {
			last, lastPass = wanted, time.Now()
			if err := c.updatePublicNames(ctx); err != nil && ctx.Err() == nil {
				c.log.Error("cannot update the names in Cloudflare", "error", err)
			}
			c.fleet.ring()
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-time.After(cloudflareInterval):
		}
	}
}

func (c *Controller) updatePublicNames(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, cloudflareTimeout)
	defer cancel()
	c.publicNames.mutex.Lock()
	defer c.publicNames.mutex.Unlock()
	wanted, err := c.wantedNames(ctx)
	if err != nil {
		return err
	}
	if wanted.tunnel.TunnelID == "" {
		c.publicNames.status.Store(&pb.Cloudflare{})
		return nil
	}
	status := &pb.Cloudflare{Connected: true, Leaving: wanted.tunnel.Leaving}
	key, err := c.secrets.open(apiKeyName, wanted.tunnel.APIKey)
	account := cloudflare.Account{URL: c.publicNames.url, Key: string(key)}
	if err == nil && wanted.tunnel.Leaving {
		if err = c.leaveCloudflare(ctx, account, wanted.tunnel); err == nil {
			status = &pb.Cloudflare{}
		}
	} else if err == nil {
		err = readAccount(ctx, account, wanted, status)
	}
	if err != nil {
		// The names stay as they are in Cloudflare, so the last known state is the best one.
		last := c.publicNames.status.Load()
		status.Domains, status.Names, status.Online = last.GetDomains(), last.GetNames(), last.GetOnline()
		status.Problem = err.Error()
	}
	c.publicNames.status.Store(status)
	return err
}

// readAccount fills the status and corrects the names.
func readAccount(ctx context.Context, account cloudflare.Account, wanted wantedNames, status *pb.Cloudflare) error {
	online, err := account.TunnelOnline(ctx, wanted.tunnel.AccountID, wanted.tunnel.TunnelID)
	if err != nil {
		return err
	}
	zones, err := account.Zones(ctx)
	if err != nil {
		return err
	}
	status.Online, status.Domains = online, domainsOf(zones)
	problems := map[string]string{}
	for _, host := range wanted.hosts {
		problems[host] = "No domain of the API key contains " + host + "."
	}
	for _, zone := range zones {
		var hosts []string
		for _, host := range wanted.hosts {
			if domainOf(host, status.GetDomains()) == zone.Name {
				hosts = append(hosts, host)
			}
		}
		if err := updateZone(ctx, account, zone, wanted.tunnel.TunnelID, hosts, problems); err != nil {
			status.Problem = err.Error()
		}
	}
	for _, host := range wanted.hosts {
		status.Names = append(status.Names, &pb.PublicName{Host: host, Problem: problems[host]})
	}
	return ctx.Err()
}

// updateZone creates the missing names and removes the extra ones. It returns an error only for an extra name that stays.
func updateZone(ctx context.Context, account cloudflare.Account, zone cloudflare.Zone, tunnelID string, hosts []string, problems map[string]string) error {
	records, err := account.Records(ctx, zone.ID, tunnelID)
	if err != nil {
		for _, host := range hosts {
			problems[host] = fmt.Sprintf("Firekeeper cannot check the name %s. %v.", host, err)
		}
		return nil
	}
	for _, host := range hosts {
		delete(problems, host)
		if slices.ContainsFunc(records, func(record cloudflare.Record) bool { return record.Name == host }) {
			continue
		}
		if err := account.AddRecord(ctx, zone.ID, host, tunnelID); err != nil {
			problems[host] = fmt.Sprintf("The name %s is not in Cloudflare. %v.", host, err)
		}
	}
	var failed error
	for _, record := range records {
		if slices.Contains(hosts, record.Name) {
			continue
		}
		if err := account.RemoveRecord(ctx, zone.ID, record.ID); err != nil {
			failed = fmt.Errorf("the old name %s is still in Cloudflare: %w", record.Name, err)
		}
	}
	return failed
}

// leaveCloudflare deletes everything that Firekeeper made in the account, and forgets the key last.
func (c *Controller) leaveCloudflare(ctx context.Context, account cloudflare.Account, tunnel store.Cloudflare) error {
	event := store.Event{Kind: "cloudflare.disconnected", Message: "deleted the tunnel and its names in Cloudflare"}
	err := deleteTunnel(ctx, account, tunnel)
	if errors.Is(err, cloudflare.ErrKey) {
		event.Severity = store.SeverityWarning
		event.Message = "Cloudflare refused a part of the disconnect. Delete the tunnel " + tunnel.TunnelID + " and the DNS records that lead to it in the dashboard of Cloudflare, if they are still there"
	} else if err != nil {
		return err
	}
	return c.store.Write(ctx, actorController, func(tx *store.Tx) error {
		if err := tx.ForgetCloudflare(); err != nil {
			return err
		}
		return tx.AddEvent(event)
	})
}

// deleteTunnel does as much as the key allows, and then returns ErrKey if something was refused.
func deleteTunnel(ctx context.Context, account cloudflare.Account, tunnel store.Cloudflare) error {
	zones, err := account.Zones(ctx)
	if err != nil {
		return err
	}
	var refused error
	for _, zone := range zones {
		records, err := account.Records(ctx, zone.ID, tunnel.TunnelID)
		if errors.Is(err, cloudflare.ErrKey) {
			refused = err
			continue
		}
		if err != nil {
			return err
		}
		for _, record := range records {
			if err := account.RemoveRecord(ctx, zone.ID, record.ID); errors.Is(err, cloudflare.ErrKey) {
				refused = err
			} else if err != nil {
				return err
			}
		}
	}
	if err := account.DeleteTunnel(ctx, tunnel.AccountID, tunnel.TunnelID); err != nil {
		return err
	}
	return refused
}

func domainsOf(zones []cloudflare.Zone) (domains []string) {
	for _, zone := range zones {
		domains = append(domains, zone.Name)
	}
	slices.Sort(domains)
	return domains
}

// domainOf returns the longest domain that contains the host, or nothing.
func domainOf(host string, domains []string) (longest string) {
	for _, domain := range domains {
		if (host == domain || strings.HasSuffix(host, "."+domain)) && len(domain) > len(longest) {
			longest = domain
		}
	}
	return longest
}
