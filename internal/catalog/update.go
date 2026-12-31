package catalog

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"

	"github.com/distribution/reference"

	"github.com/kodykebab/firekeeper/internal/model"
)

var numbers = regexp.MustCompile(`\d+`)

// Update is a newer version of an app that a stack has.
type Update struct {
	App App
	// From is the present version.
	From string
	// Images holds the image of each workload that changes.
	Images map[string]string
	// Access holds the new access of each workload that gets more, and Rights says it in words.
	Access map[string]model.Access
	Rights []string
	// Major means that the first number of the version changes, so the app can work differently.
	Major bool
}

// RegistryUpdate changes only the pinned image, never access, commands or mounts.
func RegistryUpdate(intent model.Intent, candidate, releases string) (Update, bool) {
	current := intent.Container.Image
	older, major, same := compare(current, candidate)
	if !same || !older || !pinned.MatchString(candidate) {
		return Update{}, false
	}
	if major {
		image, err := reference.ParseNormalizedNamed(current)
		if err != nil {
			return Update{}, false
		}
		switch reference.Path(image) {
		case "library/postgres", "library/mysql", "library/mariadb":
			return Update{}, false
		}
	}
	app := App{Name: "@" + intent.Name, Title: intent.Name, Version: version(candidate), Homepage: releases}
	return Update{App: app, From: version(current), Major: major, Images: map[string]string{intent.Name: candidate}}, true
}

// UpdateFor returns the update of the app in a stack, which can have no images. It returns false when the stack does not
// have the app. It knows an app by the names and the images of its workloads.
func (a App) UpdateFor(intents []model.Intent) (Update, bool) {
	stack, err := a.Draft("any", "any", "any.local")
	if a.Page == nil {
		stack, err = a.Draft("any", "any", "")
	}
	if err != nil {
		return Update{}, false
	}
	update := Update{App: a, Images: map[string]string{}, Access: map[string]model.Access{}}
	for _, workload := range stack.Workloads {
		wanted := workload.Intent
		index := slices.IndexFunc(intents, func(intent model.Intent) bool { return intent.Name == wanted.Name })
		if index < 0 || intents[index].Container == nil || intents[index].Container.Existing != nil || intents[index].Container.Build != nil {
			return Update{}, false
		}
		present := intents[index].Container.Image
		older, major, same := compare(present, wanted.Container.Image)
		if !same {
			return Update{}, false
		}
		_, hasDump := stack.Backup.Dumps[wanted.Name]
		if hasDump && major {
			continue // a database cannot always read the files of an earlier major version
		}
		if access, rights := widen(intents[index], *wanted.Container); len(rights) > 0 {
			update.Access[wanted.Name], update.Rights = access, append(update.Rights, rights...)
		}
		if !older {
			continue
		}
		update.Images[wanted.Name] = wanted.Container.Image
		if a.Page == nil || wanted.Name == a.Page.Workload {
			update.From, update.Major = version(present), major
		}
	}
	if len(update.Images) > 0 {
		for name := range update.Access {
			if update.Images[name] == "" {
				update.Images[name] = intents[slices.IndexFunc(intents, func(intent model.Intent) bool { return intent.Name == name })].Container.Image
			}
		}
	}
	if update.From == "" {
		update.From = a.Version // only a database of the app changes
	}
	return update, true
}

// compare reports whether the present image is older than the wanted one. Two repositories are not the same app.
func compare(present, wanted string) (older, major, same bool) {
	one, oneErr := reference.ParseNormalizedNamed(present)
	two, twoErr := reference.ParseNormalizedNamed(wanted)
	if oneErr != nil || twoErr != nil || one.Name() != two.Name() {
		return false, false, false
	}
	from, to := parts(version(present)), parts(version(wanted))
	if len(from) == 0 {
		return false, false, true // a tag such as latest has no order
	}
	return slices.Compare(from, to) < 0, from[0] != to[0], true
}

// version returns the tag of an image, or "".
func version(image string) string {
	named, err := reference.ParseNormalizedNamed(image)
	if tagged, ok := named.(reference.Tagged); err == nil && ok {
		return tagged.Tag()
	}
	return ""
}

func parts(version string) []int {
	var result []int
	for _, text := range numbers.FindAllString(version, -1) {
		number, _ := strconv.Atoi(text)
		result = append(result, number)
	}
	return slices.Clip(result)
}

// Updates returns the updates for the apps of a stack, sorted by name. An app that comes earlier in the list owns its
// workloads, so another catalog cannot change an app of Firekeeper.
func Updates(apps []App, intents []model.Intent) []Update {
	var updates []Update
	for _, app := range apps {
		update, found := app.UpdateFor(intents)
		if !found {
			continue
		}
		if len(update.Images) > 0 {
			updates = append(updates, update)
		}
		intents = slices.DeleteFunc(slices.Clone(intents), func(intent model.Intent) bool { return app.owns(intent.Name) })
	}
	slices.SortFunc(updates, func(a, b Update) int { return cmp.Compare(a.App.ID(), b.App.ID()) })
	return updates
}
