package manifest

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/kodykebab/firekeeper/internal/model"
)

// link is the YAML form of model.Link.
type link struct {
	Workload string `yaml:"workload"`
	Port     uint16 `yaml:"port"`
}

func (d document) links() ([]model.Link, error) {
	var links []model.Link
	for _, name := range slices.Sorted(maps.Keys(d.Links)) {
		link, err := d.Links[name].model(name)
		if _, taken := d.Workloads[name]; err == nil && taken {
			err = errors.New("a workload of this stack has the same name")
		}
		if err == nil && link.Stack == d.Name {
			err = errors.New("the containers of one stack find each other without a link")
		}
		if err != nil {
			return nil, fmt.Errorf("links.%s: %w", name, err)
		}
		links = append(links, link)
	}
	return links, nil
}

func (l link) model(name string) (model.Link, error) {
	stack, workload, _ := strings.Cut(l.Workload, "/")
	switch {
	case !namePattern.MatchString(name):
		return model.Link{}, errors.New("the name must have 1 to 32 lowercase letters, digits or hyphens")
	case !namePattern.MatchString(stack) || !namePattern.MatchString(workload):
		return model.Link{}, errors.New("workload must be STACK/WORKLOAD, such as shop/postgres")
	case l.Port == 0:
		return model.Link{}, errors.New("port is required")
	}
	return model.Link{Name: name, Stack: stack, Workload: workload, Port: l.Port}, nil
}
