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

//go:embed templates/topics.rs.tmpl
var topicsRustTemplate string

func emitCategoriesTemplate(name, source string, c categoryContract) ([]byte, error) {
	kindOf := map[string]string{}
	for _, cat := range c.Categories {
		kindOf[cat.ID] = cat.Kind
		if cat.Parent != "" {
			kindOf[cat.ID] = kindOf[cat.Parent]
		}
	}
	tmpl, err := template.New(name).Funcs(template.FuncMap{
		"quote":  strconv.Quote,
		"pascal": pascalName,
		"kinds":  topicKinds,
		"kindOf": func(id string) string { return kindOf[id] },
		// A field absent from the contract is null in TypeScript.
		"orNull": func(value string) string {
			if value == "" {
				return "null"
			}
			return strconv.Quote(value)
		},
		"heading": func(cat category) string {
			if cat.Title == "" {
				return cat.Label
			}
			return cat.Title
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

// emitTopicsRust writes the topics alone: an install checks what an entry says
// it is, and only a screen decides where that is shown.
func emitTopicsRust(c categoryContract) ([]byte, error) {
	return emitCategoriesTemplate("topics.rs", topicsRustTemplate, c)
}
