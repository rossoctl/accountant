package events

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

// e2Allowlist implements §7 E2: "The host-facing input types have no field of type string for
// content. A test walks the input types by reflection and fails on a string field that is not
// listed in an allowlist with its rule." The key is "<Type>.<Field>", with "{key}" or "{elem}"
// appended for a map key or a slice element. The value is the rule that keeps the field from
// carrying free text: a hash (§5), a fixed or host-declared enum (E1), a format check, or (rarely) a
// documented judgment call to keep a value verbatim. TestE2NoFreeText fails when a host-facing type
// gains a string-shaped field with no entry here, so a reviewer must add one on purpose.
var e2Allowlist = map[string]string{
	// Request / Ping / Signal envelopes.
	"Request.Extra{key}":       "extra key: checked at WithExtra (format) and dropped if undeclared at use (encodeExtraValues)",
	"Ping.Extra{key}":          "extra key: same as Request.Extra",
	"HostFacts.ConfigJSON":     "hashed: id_hash(\"config\", ...) into cg.engine.config_hash, never sent in clear",
	"PingHostFacts.ConfigJSON": "hashed: same as HostFacts.ConfigJSON",
	"Ping.Window":              "hashed: id_hash(\"change\", ...) into cg.ping.window",
	"Ping.ParentThreadID":      "hashed: same as a request's thread.parent (threadID)",
	"Ping.CallID":              "hashed: id_hash(\"call\", ...) into call.id, same as Call.ID",
	"Signal.Session":           "hashed: id_hash(\"session\", ...)",
	"Signal.User":              "hashed: id_hash(\"user\", ...)",
	"Signal.Tenant":            "hashed: id_hash(\"tenant\", ...)",
	"Signal.Event":             "fixed enum (encodeSignal)",
	"Signal.Kind":              "fixed enum, conditioned on Event (signalKind)",
	"Signal.Effect":            "fixed enum (encodeSignal)",

	// §6.2 identity.
	"IdentityFacts.UserHash":            "hashed: id_hash(\"user\", ...)",
	"IdentityFacts.ProviderRequestHash": "hashed: id_hash(\"provider_request\", ...)",
	"IdentityFacts.TenantHash":          "hashed: id_hash(\"tenant\", ...)",
	"IdentityFacts.ProjectHash":         "hashed: id_hash(\"project\", ...)",
	"IdentityFacts.WorkloadHash":        "hashed: id_hash(\"workload\", ...)",

	// §6.3 client/route.
	"RouteFacts.ClientName":     "fixed enum (resolveEnum)",
	"RouteFacts.ClientVersion":  "format check (clientVersionPattern); kept only for a known ClientName",
	"RouteFacts.Provider":       "fixed enum (encodeEnum)",
	"RouteFacts.Dialect":        "fixed enum (encodeEnum)",
	"RouteFacts.HostHash":       "hashed: id_hash(\"host\", ...)",
	"RouteFacts.ModelRequested": "format check (modelIDPattern), else other (encodeModelID)",
	"RouteFacts.ThinkingMode":   "fixed enum (encodeEnum)",
	"RouteFacts.ToolChoice":     "fixed enum (encodeEnum)",

	// §6.6 response / §6.6.1 limits.
	"ResponseFacts.ErrorKind":      "fixed enum (enumOrOther)",
	"ResponseFacts.StopReason":     "fixed enum (enumOrOther)",
	"ResponseFacts.ToolUseBy{key}": "tool key, resolved from the raw name (toolKeyMap), never the raw name",
	"LimitFacts.Sub5hStatus":       "fixed enum (enumOrOther)",
	"LimitFacts.Sub7dStatus":       "fixed enum (enumOrOther)",

	// §6.5 structure / §6.5.1 trigger / §6.5.2 tool declarations.
	"StructureFacts.TokensBasis":      "fixed enum (enumOrOther)",
	"TriggerFacts.Kind":               "fixed enum (enumOrOther)",
	"TriggerFacts.Basis":              "fixed enum (enumOrOther)",
	"TriggerFacts.ToolResultsBy{key}": "tool key, resolved from the raw name (toolKeyMap), never the raw name",
	"ToolDecl.Name":                   "allowlisted (Names.BuiltinTools) or absent; always hashed into id regardless",
	"ToolDecl.SchemaJSON":             "never emitted: used only to compute id (idHash), not sent as its own field",
	"ToolDecl.Kind":                   "fixed enum (enumOrOther)",
	"ToolDecl.State":                  "fixed enum (enumOrOther)",

	// §6.7 tokens/cost.
	"CostFacts.Source":     "fixed enum (enumOrOther)",
	"CostFacts.Provenance": "fixed enum (enumOrOther)",
	"CostFacts.Currency":   "fixed enum (enumOrOther)",
	"CostFacts.Refused":    "fixed enum (enumOrOther)",

	// §6.8 cache/acct result.
	"CacheHostFacts.HostPhase":      "fixed enum (enumOrOther)",
	"CacheHostFacts.HostMissReason": "host-declared enum (Names.Enums[\"cache.host_miss_reason\"]), else other",

	// §6.9 operations.
	"OpsHostFacts.MarkerBytes{key}":   "an operation id, used only to index into acct.ops; never emitted as a string",
	"OpsHostFacts.Calls{key}":         "an operation id, used only to index into acct.ops; never emitted as a string",
	"CallFacts.Component":             "allowlisted (Names.Components), else other (opsOptionalEnum)",
	"CallFacts.Purpose":               "fixed enum (opsOptionalEnum)",
	"CallFacts.Rejection":             "host-declared enum (Names.Enums[\"acct.ops.call.rejection\"]), else other",
	"CallFacts.ID":                    "hashed: id_hash(\"call\", ...) into acct.ops[].call.id",
	"CallFacts.Reason":                "host-declared enum (Names.Enums[\"call.reason\"]) plus keepalive, else other (callReason)",
	"OpsHostFacts.AppliedCalls{key}":  "an operation id, used only to index into acct.ops; never emitted as a string",
	"OpsHostFacts.AppliedCalls{elem}": "hashed: id_hash(\"call\", ...) into acct.ops[].applied_call",

	// §6.9.1-6.9.3 cg engine / components / keeper.
	"CGEngineFacts.Mode":               "fixed enum (opsEnumOr)",
	"CGEngineFacts.FallbackReason":     "fixed enum (opsOptionalEnum)",
	"CGEngineFacts.Preset":             "Names.Presets plus fixed literals, else other (presetOr)",
	"CGEngineFacts.CompactionPointSrc": "fixed enum (opsOptionalEnum)",
	"SweepFacts.WarmGate":              "host-declared enum (Names.Enums[\"cg.sweep.warm_gate\"]), else other",
	"ExpandOrigin.Origin":              "allowlisted (Names.Operators), else other (opsEnumOr)",
	"DeferFacts.ClientSearchDisabled":  "host-declared enum (Names.Enums[\"cg.defer.client_search_disabled\"])",
	"DeferFacts.Probe":                 "host-declared enum (Names.Enums[\"cg.defer.probe\"])",
	"SplitFacts.TailHash":              "hashed: id_hash(\"prefix\", ...) into cg.split.tail_hash",
	"SummaryFacts.GateBasis":           "fixed enum (opsEnumOr)",
	"ComponentFact.Name":               "allowlisted (Names.Components), else other (opsEnumOr)",
	"ComponentFact.Action":             "fixed enum (opsEnumOr)",
	"ComponentFact.Reason":             "host-declared per-component enum (Names.Reasons), else other",
	"ComponentFact.Gates{key}":         "format check only (extraKeyPattern), no closed list; malformed keys dropped",
	"KeeperFacts.WaitCause":            "fixed enum (opsOptionalEnum)",
	"KeeperFacts.Strategy":             "host-declared enum (Names.Enums[\"cg.ka.strategy\"])",
	"KeeperFacts.SkipReason":           "host-declared enum (Names.Enums[\"cg.ka.skip_reason\"])",

	// §6.9.4 plugins.
	"PluginFact.Name":      "allowlisted (Names.Plugins), else other (nameOrOther)",
	"PluginFact.Direction": "fixed enum (enumOrOther)",
	"PluginFact.Phase":     "fixed enum (enumOrOther)",
	"PluginFact.Action":    "judgment call: no closed list, format check only (extraKeyPattern); see plugins.go doc",
	"PluginFact.Reason":    "host-declared per-plugin enum (Names.Reasons), else other (nameOrOther)",

	// §6.10 ping.
	"PingHostFields.Kind":           "fixed enum (enumOrOther)",
	"PingHostFields.Outcome":        "fixed enum (enumOrOther)",
	"PingHostFields.RefuseReason":   "fixed enum (enumOrOther, pingRefuseReasons)",
	"PingHostFields.ErrorKind":      "fixed enum (enumOrOther, pingErrorKinds)",
	"PingHostFields.Currency":       "fixed enum (enumOrOther), same list as cost.currency",
	"PingHostFields.SummaryRefresh": "fixed enum (enumOrOther, pingSummaryRefreshValues)",

	// §6.6.2 error class.
	"ErrorClassFacts.ProviderType": "fixed allowlist (enumOrOther, errorProviderTypes)",
	"ErrorClassFacts.Class":        "fixed enum (enumOrOther, errorClasses)",

	// §6.15 call.
	"Call.Session":                  "hashed: id_hash(\"session\", ...)",
	"Call.ID":                       "hashed: id_hash(\"call\", ...) into call.id",
	"Call.ParentRequestID":          "hashed: id_hash(\"request\", ...) into call.parent_request_hash",
	"Call.Extra{key}":               "extra key: same as Request.Extra",
	"CallHostFacts.ConfigJSON":      "hashed: same as HostFacts.ConfigJSON",
	"CallHostFields.Reason":         "host-declared enum (Names.Enums[\"call.reason\"]) plus keepalive, else other (callReason)",
	"CallHostFields.Component":      "allowlisted (Names.Components), else other (opsOptionalEnum)",
	"CallHostFields.Purpose":        "fixed enum (opsOptionalEnum)",
	"CallHostFields.Outcome":        "fixed enum (enumOrOther, callOutcomes)",
	"CallHostFields.ErrorKind":      "fixed enum (enumOrOther, pingErrorKinds)",
	"CallHostFields.Currency":       "fixed enum (enumOrOther), same list as cost.currency",
	"KeepAliveFacts.Window":         "hashed: id_hash(\"change\", ...) into call.keepalive.window",
	"KeepAliveFacts.Kind":           "fixed enum (enumOrOther, pingKinds)",
	"KeepAliveFacts.RefuseReason":   "fixed enum (enumOrOther, pingRefuseReasons)",
	"KeepAliveFacts.SummaryRefresh": "fixed enum (enumOrOther, pingSummaryRefreshValues)",
}

// eventsPkgPath is this module's own package path, used to stop e2Walk at the boundary of the
// accountant root module. Request and the other host-facing types embed accountant types directly
// (RequestMeta, Thread, Operation, Result, ...); those are the root library's own fields, each
// already read by one specific, already-reviewed line of this module's own encoders (for example
// RequestMeta.Session is hashed in encodeIdentity, Operation.ID is only ever a map key in ops.go).
// E2 is about the types this module itself defines for a host to fill in; the accountant library is
// a separate module with its own tests and docs, so e2Walk does not cross into it.
var eventsPkgPath = reflect.TypeOf(Request{}).PkgPath()

// e2Walk walks t by reflection, visiting every exported field reachable from it within this
// package, and reports "<Type>.<Field>" (with "{key}" or "{elem}" appended for a map key or a
// slice/map element) for every field, slice element or map key/element of kind string. visited
// guards against walking the same struct type twice.
func e2Walk(t reflect.Type, visited map[reflect.Type]bool, report func(key string)) {
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || t.PkgPath() != eventsPkgPath || visited[t] {
		return
	}
	visited[t] = true
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" { // unexported
			continue
		}
		key := t.Name() + "." + f.Name
		ft := f.Type
		for ft.Kind() == reflect.Ptr {
			ft = ft.Elem()
		}
		switch ft.Kind() {
		case reflect.String:
			report(key)
		case reflect.Struct:
			e2Walk(ft, visited, report)
		case reflect.Slice:
			et := elemType(ft)
			if et.Kind() == reflect.String {
				report(key + "{elem}")
			} else if et.Kind() == reflect.Struct {
				e2Walk(et, visited, report)
			}
		case reflect.Map:
			if ft.Key().Kind() == reflect.String {
				report(key + "{key}")
			}
			et := elemType(ft)
			if et.Kind() == reflect.String {
				report(key + "{elem}")
			} else if et.Kind() == reflect.Struct {
				e2Walk(et, visited, report)
			}
		}
	}
}

// elemType is ft.Elem() with pointers followed through.
func elemType(ft reflect.Type) reflect.Type {
	et := ft.Elem()
	for et.Kind() == reflect.Ptr {
		et = et.Elem()
	}
	return et
}

// e2Keys collects every e2Walk key reachable from Request, Ping, Signal and Call, the module's
// host-facing input types (docs/events/events.md §8).
func e2Keys() map[string]bool {
	visited := map[reflect.Type]bool{}
	keys := map[string]bool{}
	for _, root := range []reflect.Type{
		reflect.TypeOf(Request{}),
		reflect.TypeOf(Ping{}),
		reflect.TypeOf(Signal{}),
		reflect.TypeOf(Call{}),
	} {
		e2Walk(root, visited, func(key string) { keys[key] = true })
	}
	return keys
}

// TestE2NoFreeText walks every host-facing input type by reflection (Request, Ping, Signal, and
// everything reachable from them) and fails on a string-shaped field, slice element, or map key/
// element whose "<Type>.<Field>" is not in e2Allowlist (docs/events/events.md §7 E2). Adding a field
// here on purpose means adding an allowlist entry naming the rule that keeps it from being free text.
func TestE2NoFreeText(t *testing.T) {
	var missing []string
	for key := range e2Keys() {
		if _, ok := e2Allowlist[key]; !ok {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Errorf("fields with no E2 allowlist entry (add one to e2Allowlist naming the rule that keeps it from being free text):\n  %s",
			strings.Join(missing, "\n  "))
	}
}

// TestE2AllowlistHasNoStaleEntries checks the other direction: every e2Allowlist entry still names a
// field that exists, so a rename or removal is caught instead of leaving a dead entry that would hide
// a real gap later.
func TestE2AllowlistHasNoStaleEntries(t *testing.T) {
	live := e2Keys()
	var stale []string
	for key := range e2Allowlist {
		if !live[key] {
			stale = append(stale, key)
		}
	}
	if len(stale) > 0 {
		sort.Strings(stale)
		t.Errorf("e2Allowlist entries with no matching field (remove or fix the rename):\n  %s", strings.Join(stale, "\n  "))
	}
}
