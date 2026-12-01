package engine

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"

	"github.com/wolfymaster/woofx3/common/eventrules"
)

// subjectsFile holds the cloudevents Subject constants: what an engine
// service subscribes to, serves or publishes as itself.
const subjectsFile = "../../../shared/common/golang/cloudevents/subjects.go"

// concreteSubject turns a subscription pattern into a subject that matches
// it, since what must be refused is a publish that would reach the
// subscriber.
func concreteSubject(pattern string) string {
	tokens := strings.Split(pattern, ".")
	for i, t := range tokens {
		if t == "*" || t == ">" {
			tokens[i] = "x"
		}
	}
	return strings.Join(tokens, ".")
}

// subjectLiterals is every string literal in subjectsFile, keyed by the
// constant it is assigned to when it is a Subject constant.
func subjectLiterals(t *testing.T) (constants map[string]string, literals []string) {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), subjectsFile, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", subjectsFile, err)
	}
	constants = map[string]string{}
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.ValueSpec:
			ident, ok := node.Type.(*ast.Ident)
			if !ok || ident.Name != "Subject" {
				return true
			}
			for i, value := range node.Values {
				if lit, ok := value.(*ast.BasicLit); ok {
					constants[node.Names[i].Name] = unquote(t, lit)
				}
			}
		case *ast.BasicLit:
			if node.Kind == token.STRING {
				literals = append(literals, unquote(t, node))
			}
		}
		return true
	})
	return constants, literals
}

func unquote(t *testing.T, lit *ast.BasicLit) string {
	t.Helper()
	s, err := strconv.Unquote(lit.Value)
	if err != nil {
		t.Fatalf("unquote %s: %v", lit.Value, err)
	}
	return s
}

// Read from the source so a Subject constant added later without a
// namespace in the event rules fails here rather than going unnoticed.
func TestNoWorkflowMayPublishASubjectConstant(t *testing.T) {
	constants, _ := subjectLiterals(t)
	if len(constants) < 50 {
		t.Fatalf("found only %d Subject constants; is %s still parsed right?", len(constants), subjectsFile)
	}
	for name, subject := range constants {
		if eventrules.MayPublish(eventrules.PublisherWorkflow, concreteSubject(subject)) == nil {
			t.Errorf("%s = %q is open to workflows; give it a namespace in event-rules.json", name, subject)
		}
	}
}

// An upload may declare events under module.<its id>. but never under a
// namespace the engine publishes module lifecycle events in, so the second
// token of every module.* subject must be one of the module namespace's
// reserved segments.
func TestNoModuleOwnsAnEngineModuleSubject(t *testing.T) {
	_, literals := subjectLiterals(t)
	checked := 0
	for _, subject := range literals {
		rest, ok := strings.CutPrefix(subject, "module.")
		if !ok {
			continue
		}
		checked++
		segment, _, _ := strings.Cut(rest, ".")
		if eventrules.MayDeclare(segment, concreteSubject(subject)+".x", eventrules.ProvenanceUser) == nil {
			t.Errorf("module %q may declare %q; add %q to the module namespace's reservedSegments", segment, subject, segment)
		}
	}
	if checked == 0 {
		t.Fatalf("found no module.* subjects in %s; is it still parsed right?", subjectsFile)
	}
}
