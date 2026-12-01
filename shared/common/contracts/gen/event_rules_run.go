package main

import (
	"fmt"
	"os"
	"path/filepath"
)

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
