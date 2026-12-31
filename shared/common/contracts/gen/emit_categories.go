package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"strconv"
	"text/template"
)

//go:embed templates/categories.ts.tmpl
var categoriesTSTemplate string

//go:embed templates/categories.rs.tmpl
var categoriesRustTemplate string

func emitCategoriesTemplate(name, source string, c categoryContract) ([]byte, error) {
	tmpl, err := template.New(name).Funcs(template.FuncMap{
		"quote":  strconv.Quote,
		"pascal": pascalName,
		"kinds":  entryKinds,
		"shared": c.isShared,
		// A field absent from the contract is null in TypeScript.
		"orNull": func(value string) string {
			if value == "" {
				return "null"
			}
			return strconv.Quote(value)
		},
	}).Parse(source)
	if err != nil {
		return nil, fmt.Errorf("parsing %s template: %w", name, err)
	}
	var out bytes.Buffer
	data := struct {
		Source string
		categoryContract
	}{categoriesSource, c}
	if err := tmpl.Execute(&out, data); err != nil {
		return nil, fmt.Errorf("executing %s template: %w", name, err)
	}
	return out.Bytes(), nil
}

func emitCategoriesTS(c categoryContract) ([]byte, error) {
	return emitCategoriesTemplate("categories.ts", categoriesTSTemplate, c)
}

// emitCategoriesRust writes the values alone: an install checks what an entry says
// it is, and only a screen decides where that is shown.
func emitCategoriesRust(c categoryContract) ([]byte, error) {
	return emitCategoriesTemplate("categories.rs", categoriesRustTemplate, c)
}
