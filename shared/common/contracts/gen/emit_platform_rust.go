package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"strings"
	"text/template"
)

//go:embed templates/platform_gateway.rs.tmpl
var platformRustTemplateSource string

type rustGatewayName struct {
	Key   string
	Const string
	Value string
}

type platformRustData struct {
	Source     string
	Subjects   []rustGatewayName
	ReplyTypes []rustGatewayName
}

// emitPlatformRust emits the subjects and reply types as constants, so Rust
// code names a gateway subject through the contract and not a literal.
func emitPlatformRust(c platformGateway) ([]byte, error) {
	data := platformRustData{Source: platformGatewaySource}
	for _, e := range c.Subjects.entries("subjects") {
		data.Subjects = append(data.Subjects, rustGatewayEntry(e))
	}
	for _, e := range c.ReplyTypes.entries("replyTypes") {
		data.ReplyTypes = append(data.ReplyTypes, rustGatewayEntry(e))
	}
	tmpl, err := template.New("platform-rust").Parse(platformRustTemplateSource)
	if err != nil {
		return nil, fmt.Errorf("parsing platform gateway Rust template: %w", err)
	}
	var out bytes.Buffer
	if err := tmpl.Execute(&out, data); err != nil {
		return nil, fmt.Errorf("rendering platform gateway Rust: %w", err)
	}
	return out.Bytes(), nil
}

// rustGatewayEntry maps a ["subjects.apiExecute", value] pair to its constant.
func rustGatewayEntry(entry [2]string) rustGatewayName {
	_, key, _ := strings.Cut(entry[0], ".")
	return rustGatewayName{Key: key, Const: screamingName(key), Value: entry[1]}
}
