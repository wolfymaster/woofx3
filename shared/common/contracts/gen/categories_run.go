package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Read beside the categories contract: the contracts and the bundled manifest
// that own the names a category may use.
const (
	eventRulesFile      = "event-rules.json"
	bundledManifestFile = "../../../modules/woofx3/manifest.json"
)

func readCategoryNames(contractDir string) (categoryNames, error) {
	rules, err := readEventRules(filepath.Join(contractDir, eventRulesFile))
	if err != nil {
		return categoryNames{}, err
	}
	var names categoryNames
	for _, kind := range rules.Kinds {
		names.events = append(names.events, kind.Type)
	}

	manifestPath := filepath.Join(contractDir, bundledManifestFile)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return categoryNames{}, fmt.Errorf("reading bundled manifest: %w", err)
	}
	var manifest struct {
		Triggers []struct {
			Event string `json:"event"`
		} `json:"triggers"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return categoryNames{}, fmt.Errorf("%s: %w", manifestPath, err)
	}
	for _, trigger := range manifest.Triggers {
		names.events = append(names.events, trigger.Event)
	}

	gatewayPath := filepath.Join(contractDir, platformGatewayFile)
	raw, err = os.ReadFile(gatewayPath)
	if err != nil {
		return categoryNames{}, fmt.Errorf("reading %s: %w", gatewayPath, err)
	}
	gateway, err := parsePlatformGateway(raw)
	if err != nil {
		return categoryNames{}, fmt.Errorf("%s: %w", gatewayPath, err)
	}
	for _, action := range gateway.Actions {
		names.gatewayActions = append(names.gatewayActions, action.ID)
	}
	return names, nil
}

func readCategories(contractPath string) (categoryContract, error) {
	raw, err := os.ReadFile(contractPath)
	if err != nil {
		return categoryContract{}, fmt.Errorf("reading contract: %w", err)
	}
	names, err := readCategoryNames(filepath.Dir(contractPath))
	if err != nil {
		return categoryContract{}, err
	}
	contract, err := parseCategories(raw, names)
	if err != nil {
		return categoryContract{}, fmt.Errorf("%s: %w", contractPath, err)
	}
	return contract, nil
}

func runCategories(args []string) error {
	if len(args) != 3 {
		return fmt.Errorf("usage: gen %s", generators()["categories"].usage)
	}
	contractPath, tsPath, rustPath := args[0], args[1], args[2]
	contract, err := readCategories(contractPath)
	if err != nil {
		return err
	}
	tsSource, err := emitCategoriesTS(contract)
	if err != nil {
		return err
	}
	rustSource, err := emitCategoriesRust(contract)
	if err != nil {
		return err
	}
	if err := os.WriteFile(tsPath, tsSource, 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", tsPath, err)
	}
	if err := os.WriteFile(rustPath, rustSource, 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", rustPath, err)
	}
	return nil
}
