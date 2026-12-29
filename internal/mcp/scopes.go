package mcp

import (
	"fmt"
	"slices"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
)

// Scopes is every token scope in canonical order (AGENT-FIRST §3.5): records:read (always),
// records:plan (plan_* tools, discard_plans, list_changes), records:apply (apply_changes,
// revert_change; needs records:plan), jobs:run (retry_jobs, run_job), mail:read:self (the owner's
// own mail).
var Scopes = []string{agenttools.ScopeRecordsRead, agenttools.ScopeRecordsPlan, agenttools.ScopeRecordsApply,
	agenttools.ScopeJobsRun, agenttools.ScopeMailReadSelf}

// writeScopes are what allow_write stands for.
var writeScopes = []string{agenttools.ScopeRecordsPlan, agenttools.ScopeRecordsApply, agenttools.ScopeJobsRun}

// canonicalScopes sorts scopes in Scopes' order and drops unknown and repeated ones.
func canonicalScopes(in []string) []string {
	out := []string{}
	for _, s := range Scopes {
		if slices.Contains(in, s) {
			out = append(out, s)
		}
	}
	return out
}

// checkScopes validates and normalises a token's scopes: records:read is added, an unknown scope
// is an error, records:apply needs records:plan.
func checkScopes(in []string) ([]string, error) {
	for _, s := range in {
		if !slices.Contains(Scopes, s) {
			return nil, fmt.Errorf("%w: unknown scope %q", ErrInvalid, s)
		}
	}
	out := canonicalScopes(append([]string{agenttools.ScopeRecordsRead}, in...))
	if slices.Contains(out, agenttools.ScopeRecordsApply) && !slices.Contains(out, agenttools.ScopeRecordsPlan) {
		return nil, fmt.Errorf("%w: records:apply needs records:plan (a token applies its own plans)", ErrInvalid)
	}
	return out, nil
}

// fromFlags is what allow_write and allow_mail stand for.
func fromFlags(mail, write bool) []string {
	out := []string{agenttools.ScopeRecordsRead}
	if write {
		out = append(out, writeScopes...)
	}
	if mail {
		out = append(out, agenttools.ScopeMailReadSelf)
	}
	return canonicalScopes(out)
}

// accessScopes are a new token's scopes: Scopes when given (mail:read:self only through Mail),
// otherwise those of Mail and Write.
func accessScopes(a Access) ([]string, error) {
	if a.Scopes == nil {
		return fromFlags(a.Mail, a.Write), nil
	}
	in := slices.DeleteFunc(slices.Clone(a.Scopes), func(s string) bool { return s == agenttools.ScopeMailReadSelf })
	if a.Mail {
		in = append(in, agenttools.ScopeMailReadSelf)
	}
	return checkScopes(in)
}

// patchScopes applies p's scope changes to cur: Scopes replace the non-mail ones, AllowWrite adds or
// removes the write scopes, AllowMail mail:read:self.
func patchScopes(cur Token, p Patch) ([]string, error) {
	scopes := slices.Clone(cur.Scopes)
	if p.Scopes != nil {
		scopes = slices.DeleteFunc(slices.Clone(*p.Scopes), func(s string) bool { return s == agenttools.ScopeMailReadSelf })
		if cur.AllowMail {
			scopes = append(scopes, agenttools.ScopeMailReadSelf)
		}
	}
	if p.AllowWrite != nil {
		scopes = slices.DeleteFunc(scopes, func(s string) bool { return slices.Contains(writeScopes, s) })
		if *p.AllowWrite {
			scopes = append(scopes, writeScopes...)
		}
	}
	if p.AllowMail != nil {
		scopes = slices.DeleteFunc(scopes, func(s string) bool { return s == agenttools.ScopeMailReadSelf })
		if *p.AllowMail {
			scopes = append(scopes, agenttools.ScopeMailReadSelf)
		}
	}
	return checkScopes(scopes)
}

// flags are the REST view of scopes: allow_mail and allow_write.
func flags(scopes []string) (mail, write bool) {
	mail = slices.Contains(scopes, agenttools.ScopeMailReadSelf)
	for _, s := range writeScopes {
		write = write || slices.Contains(scopes, s)
	}
	return mail, write
}

// checkMode is mode or the default (interactive).
func checkMode(mode string) (string, error) {
	switch mode {
	case "":
		return agenttools.ModeInteractive, nil
	case agenttools.ModeInteractive, agenttools.ModeAutonomous:
		return mode, nil
	}
	return "", fmt.Errorf("%w: mode is interactive or autonomous", ErrInvalid)
}
