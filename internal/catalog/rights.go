package catalog

import (
	"fmt"
	"slices"

	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
)

// Rights says what the app can do beyond other apps. The user must agree to each line.
func Rights(stack manifest.Stack) []string {
	var rights []string
	for _, workload := range stack.Workloads {
		without := model.Intent{Name: workload.Intent.Name, Container: &model.Container{Isolate: true}}
		_, more := widen(without, *workload.Intent.Container)
		rights = append(rights, more...)
	}
	return rights
}

// widen returns the access of a container after it gets what a new version wants, and says what is new. The present
// access stays, because the user can have added some.
func widen(present model.Intent, wanted model.Container) (access model.Access, rights []string) {
	access = present.Container.Access()
	if wanted.LAN && present.Isolated() {
		access.LAN = true
		rights = append(rights, present.Name+" connects to your local network: the node, your other devices and other stacks")
	}
	for _, port := range wanted.Ports {
		if slices.ContainsFunc(access.Ports, func(open model.Port) bool {
			return open.Container == port.Container && open.Protocol == port.Protocol && (open.LAN || !port.LAN)
		}) {
			continue
		}
		access.Ports = append(slices.DeleteFunc(slices.Clone(access.Ports), func(open model.Port) bool {
			return open.Protocol == port.Protocol && (open.Container == port.Container || open.Host == port.Host)
		}), port)
		place := "only for programs on the node"
		if port.LAN {
			place = "for your local network"
		}
		rights = append(rights, fmt.Sprintf("%s opens port %d/%s of the node %s", present.Name, port.Host, port.Protocol, place))
	}
	return access, rights
}
