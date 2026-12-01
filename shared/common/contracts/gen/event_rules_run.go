package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

// eventRulesGoFile and eventRulesRuntimeFile are the names of the two files of
// the Go package, in this repository and in any copy of it.
const (
	eventRulesGoFile      = "rules_gen.go"
	eventRulesRuntimeFile = "runtime.go"
)

// packageClause is a Go file's package clause, which a copy of the runtime
// rewrites and leaves everything else byte for byte.
var packageClause = regexp.MustCompile(`(?m)^package [a-z][a-z0-9]*$`)

func readEventRules(rulesPath string) (eventRules, error) {
	raw, err := os.ReadFile(rulesPath)
	if err != nil {
		return eventRules{}, fmt.Errorf("reading rules: %w", err)
	}
	gatewayPath := filepath.Join(filepath.Dir(rulesPath), platformGatewayFile)
	gatewayRaw, err := os.ReadFile(gatewayPath)
	if err != nil {
		return eventRules{}, fmt.Errorf("reading %s: %w", gatewayPath, err)
	}
	rules, err := parseEventRules(raw, gatewayRaw)
	if err != nil {
		return eventRules{}, fmt.Errorf("%s: %w", rulesPath, err)
	}
	return rules, nil
}

func runEventRules(args []string) error {
	if len(args) != 4 {
		return fmt.Errorf("usage: gen %s", generators()["event-rules"].usage)
	}
	rulesPath, goPath, tsPath, rustPath := args[0], args[1], args[2], args[3]
	rules, err := readEventRules(rulesPath)
	if err != nil {
		return err
	}
	goSource, err := emitEventRulesGo(rules, "eventrules")
	if err != nil {
		return err
	}
	tsSource, err := emitEventRulesTS(rules)
	if err != nil {
		return err
	}
	rustSource, err := emitEventRulesRust(rules)
	if err != nil {
		return err
	}
	for _, out := range []struct {
		path   string
		source []byte
	}{{goPath, goSource}, {tsPath, tsSource}, {rustPath, rustSource}} {
		if err := os.WriteFile(out.path, out.source, 0o644); err != nil {
			return fmt.Errorf("writing %s: %w", out.path, err)
		}
	}
	return nil
}

// runEventRulesGo writes the whole Go package, the generated rules and the
// hand-written runtime, into outputDir as package goPackage. It exists for
// repositories that keep their own copy rather than importing the engine's
// module: for the same rules the copy equals the in-repo package but for
// the package clause.
func runEventRulesGo(args []string) error {
	if len(args) != 4 {
		return fmt.Errorf("usage: gen %s", generators()["event-rules-go"].usage)
	}
	rulesPath, runtimePath, goPackage, outputDir := args[0], args[1], args[2], args[3]
	rules, err := readEventRules(rulesPath)
	if err != nil {
		return err
	}
	rulesSource, err := emitEventRulesGo(rules, goPackage)
	if err != nil {
		return err
	}
	runtime, err := os.ReadFile(runtimePath)
	if err != nil {
		return fmt.Errorf("reading runtime: %w", err)
	}
	runtimeSource, err := renamePackage(runtime, goPackage)
	if err != nil {
		return fmt.Errorf("%s: %w", runtimePath, err)
	}
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", outputDir, err)
	}
	for name, source := range map[string][]byte{eventRulesGoFile: rulesSource, eventRulesRuntimeFile: runtimeSource} {
		path := filepath.Join(outputDir, name)
		if err := os.WriteFile(path, source, 0o644); err != nil {
			return fmt.Errorf("writing %s: %w", path, err)
		}
	}
	return nil
}

// renamePackage replaces a Go file's one package clause.
func renamePackage(source []byte, goPackage string) ([]byte, error) {
	if !goPackageName.MatchString(goPackage) {
		return nil, fmt.Errorf("%q is not a Go package name matching %s", goPackage, goPackageName)
	}
	clauses := packageClause.FindAllIndex(source, -1)
	if len(clauses) != 1 {
		return nil, fmt.Errorf("want exactly one package clause, found %d", len(clauses))
	}
	start, end := clauses[0][0], clauses[0][1]
	renamed := append([]byte{}, source[:start]...)
	renamed = append(renamed, "package "+goPackage...)
	return append(renamed, source[end:]...), nil
}
