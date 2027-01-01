// Command reference lists the public reads and their reachable protobuf types.
package main

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	rpc "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

func main() {
	var out strings.Builder
	out.WriteString("# Read API reference\n\nGenerated from the protobuf schemas. See [authentication and examples](api.md) before making a call. All methods are unary Connect requests over HTTP/2.\n\n")
	out.WriteString("| Procedure | Request | Response |\n| --- | --- | --- |\n")
	types := map[protoreflect.Name]string{}
	var describe func(protoreflect.Descriptor) string
	describe = func(d protoreflect.Descriptor) string {
		name := d.Name()
		if d.ParentFile().Package() == "google.protobuf" {
			return string(d.FullName())
		}
		link := fmt.Sprintf("[%s](#%s)", name, strings.ToLower(string(name)))
		if _, seen := types[name]; seen {
			return link
		}
		types[name] = ""
		var entry strings.Builder
		fmt.Fprintf(&entry, "\n## %s\n\n", name)
		switch t := d.(type) {
		case protoreflect.MessageDescriptor:
			fields := t.Fields()
			if fields.Len() == 0 {
				entry.WriteString("Empty message.\n")
				break
			}
			entry.WriteString("| Field | Type |\n| --- | --- |\n")
			for i := 0; i < fields.Len(); i++ {
				f := fields.Get(i)
				kind := f.Kind().String()
				switch {
				case f.IsMap():
					kind = fmt.Sprintf("map of %s to %s", f.MapKey().Kind(), f.MapValue().Kind())
				case f.Message() != nil:
					kind = describe(f.Message())
				case f.Enum() != nil:
					kind = describe(f.Enum())
				}
				if f.IsList() {
					kind = "repeated " + kind
				}
				fmt.Fprintf(&entry, "| `%s` | %s |\n", f.Name(), kind)
			}
		case protoreflect.EnumDescriptor:
			for i := 0; i < t.Values().Len(); i++ {
				v := t.Values().Get(i)
				fmt.Fprintf(&entry, "- `%s` (%d)\n", v.Name(), v.Number())
			}
		}
		types[name] = entry.String()
		return link
	}
	for _, path := range []string{
		rpc.IdentityServiceWhoAmIProcedure, rpc.NodeServiceListProcedure, rpc.StackServiceListProcedure, rpc.WorkloadServiceListProcedure, rpc.DeployServiceListProcedure, rpc.DiscoveryServiceListProcedure,
	} {
		name := strings.ReplaceAll(strings.TrimPrefix(path, "/"), "/", ".")
		d, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(name))
		if err != nil {
			panic(err)
		}
		method := d.(protoreflect.MethodDescriptor)
		fmt.Fprintf(&out, "| `%s` | %s | %s |\n", path, describe(method.Input()), describe(method.Output()))
	}
	for _, name := range slices.Sorted(maps.Keys(types)) {
		out.WriteString(types[name])
	}
	if err := os.WriteFile("../docs/guide/api-reference.md", []byte(out.String()), 0644); err != nil {
		panic(err)
	}
}
