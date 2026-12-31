package catalog

// Listing describes a bundled app in the browser.
type Listing struct {
	Category   string
	Companions []string
}

var collection = map[string]Listing{
	"jellyfin":        {Category: "Media", Companions: []string{"navidrome", "audiobookshelf"}},
	"navidrome":       {Category: "Media", Companions: []string{"jellyfin"}},
	"audiobookshelf":  {Category: "Media", Companions: []string{"navidrome"}},
	"actual":          {Category: "Productivity", Companions: []string{"nextcloud"}},
	"kanboard":        {Category: "Productivity", Companions: []string{"gitea"}},
	"mealie":          {Category: "Productivity", Companions: []string{"nextcloud"}},
	"vikunja":         {Category: "Productivity", Companions: []string{"gitea"}},
	"nextcloud":       {Category: "Productivity", Companions: []string{"stirling-pdf"}},
	"freshrss":        {Category: "Reading", Companions: []string{"linkding"}},
	"linkding":        {Category: "Reading", Companions: []string{"freshrss"}},
	"miniflux":        {Category: "Reading", Companions: []string{"linkding"}},
	"flatnotes":       {Category: "Reading", Companions: []string{"privatebin"}},
	"memos":           {Category: "Reading", Companions: []string{"linkding"}},
	"silverbullet":    {Category: "Reading", Companions: []string{"linkding"}},
	"beszel":          {Category: "Monitoring", Companions: []string{"uptime-kuma"}},
	"changedetection": {Category: "Monitoring", Companions: []string{"ntfy"}},
	"grafana":         {Category: "Monitoring", Companions: []string{"prometheus"}},
	"gotify":          {Category: "Monitoring", Companions: []string{"uptime-kuma"}},
	"ntfy":            {Category: "Monitoring", Companions: []string{"changedetection"}},
	"prometheus":      {Category: "Monitoring", Companions: []string{"grafana"}},
	"uptime-kuma":     {Category: "Monitoring", Companions: []string{"gotify"}},
	"code-server":     {Category: "Development", Companions: []string{"gitea"}},
	"gitea":           {Category: "Development", Companions: []string{"code-server"}},
	"opengist":        {Category: "Development", Companions: []string{"gitea"}},
	"registry":        {Category: "Development", Companions: []string{"gitea"}},
	"adminer":         {Category: "Databases", Companions: []string{"postgres", "mysql", "mariadb"}},
	"mariadb":         {Category: "Databases", Companions: []string{"adminer"}},
	"meilisearch":     {Category: "Databases", Companions: []string{"code-server"}},
	"memcached":       {Category: "Databases", Companions: nil},
	"mysql":           {Category: "Databases", Companions: []string{"adminer"}},
	"postgres":        {Category: "Databases", Companions: []string{"adminer"}},
	"redis":           {Category: "Databases", Companions: nil},
	"n8n":             {Category: "Automation", Companions: []string{"gotify"}},
	"node-red":        {Category: "Automation", Companions: []string{"ntfy"}},
	"homepage":        {Category: "Utilities", Companions: []string{"uptime-kuma"}},
	"it-tools":        {Category: "Utilities", Companions: []string{"privatebin"}},
	"openspeedtest":   {Category: "Utilities", Companions: []string{"beszel"}},
	"privatebin":      {Category: "Utilities", Companions: []string{"flatnotes"}},
	"stirling-pdf":    {Category: "Utilities", Companions: []string{"nextcloud"}},
	"vaultwarden":     {Category: "Utilities", Companions: nil},
}

// Listing leaves community apps unclassified, even if the names match.
func (a App) Listing() Listing { return collection[a.ID()] }
