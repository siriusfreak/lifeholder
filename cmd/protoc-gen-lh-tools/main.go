// Command protoc-gen-lh-tools is the buf plugin of the agent tools (ARCH-V2 §3.2). For every method
// of an *AgentService with (lifeholder.agent.v1.tool) it writes, next to the file's .pb.go:
//
//   - <Service>ToolSpecs: the option, the method comment as the description, and the input and
//     output JSON Schemas built from the messages (proto field names, short enum values, field
//     comments as descriptions, buf.validate rules as constraints, hidden fields left out);
//   - <Service>ToolClient and <Service>Tools(client): the agenttools.Tool of each method over the
//     service's in-process Connect client, which MCP and the assistant register.
//
// and once per run (strategy: all) lhtools/registry.lhtools.go: every spec sorted by name, Tools
// over the Agent server's client, the scopes per procedure (rpc.Config.AgentScopes), the policy
// defaults per action kind and the editable fields per message. The project's rules for tools
// (rules.go) fail the generation, so a tool that breaks them is never registered.
//
// The core runs it over proto/ (buf.gen.yaml). A plugin runs it over its own
// plugins/<id>/proto/ with its own buf.gen.yaml (ADR 0001 §9), where lifeholder/agent/v1 is an
// import with the core's go_package, and these options:
//
//   - agenttools_import=<Go import path>: the package of Spec, Tool, NewProto, ActionDefault and
//     SourceTable the generated code names (default lifeholder/sdk/agenttools; a
//     plugin names the SDK's, lifeholder/sdk/agenttools);
//   - registry_package=<Go import path>: where the registry goes (default <go_package prefix>/lhtools),
//     under the same output root as the generated files;
//   - manifest=<path to lifeholder.unit.yaml>: makes it a unit's registry, held to ADR 0001 §7
//     (unitRules in rules.go): tool names start with "<id>_", procedures are in lifeholder.<id>.*,
//     action kinds are <id>.*,
//     no frozen tools, and mail (the mail:read:self scope, reads_mail) only with the manifest's mail
//     capability. registry_package without manifest is refused: a second registry is a unit's.
package main

import (
	"flag"

	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/types/pluginpb"
)

func main() {
	var cfg config
	options(&cfg).Run(func(p *protogen.Plugin) error {
		p.SupportedFeatures = uint64(pluginpb.CodeGeneratorResponse_FEATURE_PROTO3_OPTIONAL)
		return generate(p, cfg)
	})
}

// config is the plugin's options (the buf.gen.yaml opt list).
type config struct {
	agenttools string
	registry   string
	manifest   string
}

// options are the protogen options that fill cfg from the plugin parameter.
func options(cfg *config) protogen.Options {
	var fs flag.FlagSet
	fs.StringVar(&cfg.agenttools, "agenttools_import", string(defaultAgenttools), "Go import path of the agenttools package")
	fs.StringVar(&cfg.registry, "registry_package", "", "Go import path of the registry (default <go_package prefix>/lhtools)")
	fs.StringVar(&cfg.manifest, "manifest", "", "the unit's lifeholder.unit.yaml: a unit's registry, held to ADR 0001 §7")
	return protogen.Options{ParamFunc: fs.Set}
}
