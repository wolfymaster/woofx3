package eventrules

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
)

// vectorDir holds the cases the TypeScript and Rust runtimes are tested
// against too, so all three answer every rule the same way.
const vectorDir = "../../contracts/testdata/event-rules"

func readVectors[T any](t *testing.T, name string) T {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(vectorDir, name))
	if err != nil {
		t.Fatalf("reading vectors: %v", err)
	}
	var file struct {
		RulesVersion int `json:"rulesVersion"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("decoding %s: %v", name, err)
	}
	if file.RulesVersion != RulesVersion {
		t.Fatalf("%s is for rulesVersion %d; this package was generated from %d", name, file.RulesVersion, RulesVersion)
	}
	var vectors T
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatalf("decoding %s: %v", name, err)
	}
	return vectors
}

// catalogWith is the static catalog with a case's entries added.
func catalogWith(t *testing.T, entries []KindEntry) Catalog {
	t.Helper()
	c, err := StaticCatalog().With(entries...)
	if err != nil {
		t.Fatalf("adding entries: %v", err)
	}
	return c
}

// classifyRaw decodes a vector envelope as a Go caller would and classifies
// it. A field of the wrong JSON type fails decoding, which is the same
// refusal Classify gives a malformed envelope.
func classifyRaw(c Catalog, raw json.RawMessage) (Facts, error) {
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return Facts{}, errors.Join(ErrMalformedEnvelope, err)
	}
	return Classify(c, env)
}

type wantFacts struct {
	Known     bool    `json:"known"`
	Type      string  `json:"type"`
	Platform  *string `json:"platform"`
	Simulated bool    `json:"simulated"`
	Actor     *Actor  `json:"actor"`
	Amount    *int64  `json:"amount"`
	TimeMs    *int64  `json:"timeMs"`
}

func factsView(f Facts) wantFacts {
	view := wantFacts{Known: f.Entry != nil, Type: f.Type, Simulated: f.Simulated, Actor: f.Actor, Amount: f.Amount}
	if f.Platform != "" {
		view.Platform = &f.Platform
	}
	if f.Time != nil {
		ms := f.Time.UnixMilli()
		view.TimeMs = &ms
	}
	return view
}

func TestClassifyVectors(t *testing.T) {
	vectors := readVectors[struct {
		Cases []struct {
			Name     string          `json:"name"`
			Entries  []KindEntry     `json:"entries"`
			Envelope json.RawMessage `json:"envelope"`
			Facts    *wantFacts      `json:"facts"`
			Error    string          `json:"error"`
		} `json:"cases"`
		Triggers []struct {
			Trigger string `json:"trigger"`
			Type    string `json:"type"`
			Error   string `json:"error"`
		} `json:"triggers"`
		Catalogs []struct {
			Name    string      `json:"name"`
			Entries []KindEntry `json:"entries"`
			Error   *string     `json:"error"`
		} `json:"catalogs"`
	}](t, "classify.json")
	errorsByCode := map[string]error{
		"malformedEnvelope": ErrMalformedEnvelope,
		"unknownType":       ErrUnknownType,
		"pattern":           ErrPattern,
		"duplicateEntry":    ErrDuplicateEntry,
		"invalidEntry":      ErrInvalidEntry,
	}
	for _, tc := range vectors.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			f, err := classifyRaw(catalogWith(t, tc.Entries), tc.Envelope)
			if tc.Error != "" {
				if !errors.Is(err, errorsByCode[tc.Error]) {
					t.Fatalf("want %s, got %v", tc.Error, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("classify: %v", err)
			}
			if got := factsView(f); !reflect.DeepEqual(got, *tc.Facts) {
				t.Fatalf("facts = %+v; want %+v", got, *tc.Facts)
			}
		})
	}
	for _, tc := range vectors.Triggers {
		t.Run("trigger "+tc.Trigger, func(t *testing.T) {
			e, err := KindFromTrigger(StaticCatalog(), tc.Trigger)
			if tc.Error != "" {
				if !errors.Is(err, errorsByCode[tc.Error]) {
					t.Fatalf("want %s, got %v", tc.Error, err)
				}
				return
			}
			if err != nil || e.Type != tc.Type {
				t.Fatalf("got %q, %v; want %q", e.Type, err, tc.Type)
			}
		})
	}
	for _, tc := range vectors.Catalogs {
		t.Run(tc.Name, func(t *testing.T) {
			_, err := StaticCatalog().With(tc.Entries...)
			if tc.Error == nil {
				if err != nil {
					t.Fatalf("want accepted, got %v", err)
				}
				return
			}
			if !errors.Is(err, errorsByCode[*tc.Error]) {
				t.Fatalf("want %s, got %v", *tc.Error, err)
			}
		})
	}
}

type wantRetention struct {
	Class    RetentionClass `json:"class"`
	MaxAgeMs *int64         `json:"maxAgeMs"`
}

func TestPolicyVectors(t *testing.T) {
	vectors := readVectors[struct {
		Cases []struct {
			Name      string          `json:"name"`
			Entries   []KindEntry     `json:"entries"`
			Envelope  json.RawMessage `json:"envelope"`
			NowMs     int64           `json:"nowMs"`
			MaxAgeMs  *int64          `json:"maxAgeMs"`
			Policies  map[string]bool `json:"policies"`
			Retention wantRetention   `json:"retention"`
			Fresh     bool            `json:"fresh"`
		} `json:"cases"`
		ProxySubscriptions []string            `json:"proxySubscriptions"`
		StaticTypes        map[string][]string `json:"staticTypes"`
		Sources            []struct {
			Name     string   `json:"name"`
			Type     string   `json:"type"`
			Platform string   `json:"platform"`
			Want     []string `json:"want"`
		} `json:"sources"`
		EventsFrom []struct {
			Name     string   `json:"name"`
			Platform string   `json:"platform"`
			Native   string   `json:"native"`
			Want     []string `json:"want"`
		} `json:"eventsFrom"`
		ProxyNatives []struct {
			Name     string   `json:"name"`
			Platform string   `json:"platform"`
			Want     []string `json:"want"`
		} `json:"proxyNatives"`
	}](t, "policies.json")
	policies := map[string]func(Facts) bool{
		"alwaysLogged": AlwaysLogged, "browserDefault": BrowserDefault, "logWithheld": LogWithheld, "metric": Metric,
		"proxySubscription": ProxySubscription, "sessionTotal": SessionTotal, "streamTally": StreamTally,
		"wakesEngine": WakesEngine,
	}
	for _, tc := range vectors.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			f, err := classifyRaw(catalogWith(t, tc.Entries), tc.Envelope)
			if err != nil {
				t.Fatalf("classify: %v", err)
			}
			if len(tc.Policies) != len(policies) {
				t.Fatalf("the case answers %d policies; the runtime has %d", len(tc.Policies), len(policies))
			}
			for name, want := range tc.Policies {
				policy, ok := policies[name]
				if !ok {
					t.Fatalf("the case names unknown policy %q", name)
				}
				if got := policy(f); got != want {
					t.Errorf("%s = %v; want %v", name, got, want)
				}
			}
			rule := Retention(f)
			got := wantRetention{Class: rule.Class}
			if rule.MaxAge != nil {
				ms := rule.MaxAge.Milliseconds()
				got.MaxAgeMs = &ms
			}
			if !reflect.DeepEqual(got, tc.Retention) {
				t.Errorf("retention = %+v; want %+v", got, tc.Retention)
			}
			var maxAge *time.Duration
			if tc.MaxAgeMs != nil {
				d := time.Duration(*tc.MaxAgeMs) * time.Millisecond
				maxAge = &d
			}
			if got := IsFresh(f, time.UnixMilli(tc.NowMs), maxAge); got != tc.Fresh {
				t.Errorf("IsFresh = %v; want %v", got, tc.Fresh)
			}
		})
	}
	if got := ProxySubscriptions(); !reflect.DeepEqual(got, vectors.ProxySubscriptions) {
		t.Fatalf("ProxySubscriptions() = %v; want %v", got, vectors.ProxySubscriptions)
	}
	if len(vectors.StaticTypes) != len(policies) {
		t.Fatalf("staticTypes lists %d policies; the runtime has %d", len(vectors.StaticTypes), len(policies))
	}
	for name, want := range vectors.StaticTypes {
		policy, ok := policies[name]
		if !ok {
			t.Fatalf("staticTypes names unknown policy %q", name)
		}
		if got := StaticTypes(policy); !slices.Equal(got, want) {
			t.Errorf("StaticTypes(%s) = %v; want %v", name, got, want)
		}
	}
	if len(vectors.Sources) == 0 || len(vectors.EventsFrom) == 0 || len(vectors.ProxyNatives) == 0 {
		t.Fatal("policies.json has no sources, eventsFrom or proxyNatives cases")
	}
	for _, tc := range vectors.Sources {
		t.Run("sources/"+tc.Name, func(t *testing.T) {
			if got := Sources(tc.Type, tc.Platform); !reflect.DeepEqual(got, tc.Want) {
				t.Fatalf("Sources(%q, %q) = %v; want %v", tc.Type, tc.Platform, got, tc.Want)
			}
		})
	}
	for _, tc := range vectors.ProxyNatives {
		t.Run("proxyNatives/"+tc.Name, func(t *testing.T) {
			if got := ProxyNatives(tc.Platform); !reflect.DeepEqual(got, tc.Want) {
				t.Fatalf("ProxyNatives(%q) = %v; want %v", tc.Platform, got, tc.Want)
			}
		})
	}
	for _, tc := range vectors.EventsFrom {
		t.Run("eventsFrom/"+tc.Name, func(t *testing.T) {
			if got := EventsFrom(tc.Platform, tc.Native); !reflect.DeepEqual(got, tc.Want) {
				t.Fatalf("EventsFrom(%q, %q) = %v; want %v", tc.Platform, tc.Native, got, tc.Want)
			}
		})
	}
}

type wantVerdict struct {
	OK        bool        `json:"ok"`
	Code      RefusalCode `json:"code"`
	Namespace *string     `json:"namespace"`
}

func checkVerdict(t *testing.T, err error, want wantVerdict) {
	t.Helper()
	if want.OK {
		if err != nil {
			t.Fatalf("want allowed, got %v", err)
		}
		return
	}
	var refusal *Refusal
	if !errors.As(err, &refusal) {
		t.Fatalf("want a refusal %s, got %v", want.Code, err)
	}
	wantNamespace := ""
	if want.Namespace != nil {
		wantNamespace = *want.Namespace
	}
	if refusal.Code != want.Code || refusal.Namespace != wantNamespace {
		t.Fatalf("refused %s at %q; want %s at %q", refusal.Code, refusal.Namespace, want.Code, wantNamespace)
	}
}

func TestDeclareVectors(t *testing.T) {
	vectors := readVectors[struct {
		Declare []struct {
			Name       string      `json:"name"`
			ModuleID   string      `json:"moduleId"`
			Trigger    string      `json:"trigger"`
			Provenance Provenance  `json:"provenance"`
			Claimed    string      `json:"claimed"`
			Verdict    wantVerdict `json:"verdict"`
		} `json:"declare"`
		Keep []struct {
			Name       string      `json:"name"`
			ModuleID   string      `json:"moduleId"`
			Trigger    string      `json:"trigger"`
			Provenance Provenance  `json:"provenance"`
			Verdict    wantVerdict `json:"verdict"`
		} `json:"keep"`
		Claim []struct {
			Name      string      `json:"name"`
			Namespace string      `json:"namespace"`
			Verdict   wantVerdict `json:"verdict"`
		} `json:"claim"`
		Publish []struct {
			Name      string      `json:"name"`
			Publisher Publisher   `json:"publisher"`
			Type      string      `json:"type"`
			Verdict   wantVerdict `json:"verdict"`
		} `json:"publish"`
		PublishAsModule []struct {
			Name       string      `json:"name"`
			ModuleID   string      `json:"moduleId"`
			Provenance Provenance  `json:"provenance"`
			Type       string      `json:"type"`
			Verdict    wantVerdict `json:"verdict"`
		} `json:"publishAsModule"`
		AlertTaxonomy []struct {
			Name    string `json:"name"`
			Entry   string `json:"entry"`
			Default bool   `json:"default"`
		} `json:"alertTaxonomy"`
		Patterns []struct {
			Subject string `json:"subject"`
			Pattern bool   `json:"pattern"`
		} `json:"patterns"`
		Emits []struct {
			Name  string `json:"name"`
			Emits string `json:"emits"`
			Want  struct {
				Marked bool `json:"marked"`
				Actor  *struct {
					ID            string  `json:"id"`
					Login         *string `json:"login"`
					AnonymousWhen *string `json:"anonymousWhen"`
				} `json:"actor"`
			} `json:"want"`
			Error string `json:"error"`
		} `json:"emits"`
	}](t, "declare.json")
	for _, tc := range vectors.Emits {
		t.Run("emits "+tc.Name, func(t *testing.T) {
			paths, marked, err := EmitsActor(tc.Emits)
			if tc.Error != "" {
				if !errors.Is(err, ErrMalformedEmits) || tc.Error != "malformedEmits" {
					t.Fatalf("got %v; want %s", err, tc.Error)
				}
				return
			}
			if err != nil {
				t.Fatalf("EmitsActor: %v", err)
			}
			var want *ActorPaths
			if a := tc.Want.Actor; a != nil {
				want = &ActorPaths{ID: a.ID}
				if a.Login != nil {
					want.Login = *a.Login
				}
				if a.AnonymousWhen != nil {
					want.AnonymousWhen = *a.AnonymousWhen
				}
			}
			if marked != tc.Want.Marked || !reflect.DeepEqual(paths, want) {
				t.Fatalf("EmitsActor = %+v, %v; want %+v, %v", paths, marked, want, tc.Want.Marked)
			}
		})
	}
	for _, tc := range vectors.Declare {
		t.Run(tc.Name, func(t *testing.T) {
			checkVerdict(t, MayDeclare(tc.ModuleID, tc.Trigger, tc.Provenance, tc.Claimed), tc.Verdict)
		})
	}
	for _, tc := range vectors.Keep {
		t.Run("keep "+tc.Name, func(t *testing.T) {
			checkVerdict(t, MayKeep(tc.ModuleID, tc.Trigger, tc.Provenance), tc.Verdict)
		})
	}
	for _, tc := range vectors.Claim {
		t.Run("claim "+tc.Name, func(t *testing.T) {
			checkVerdict(t, MayClaim(tc.Namespace), tc.Verdict)
		})
	}
	for _, tc := range vectors.Publish {
		t.Run(tc.Name, func(t *testing.T) {
			if !tc.Publisher.Valid() {
				t.Fatalf("unknown publisher %q", tc.Publisher)
			}
			checkVerdict(t, MayPublish(tc.Publisher, tc.Type), tc.Verdict)
		})
	}
	for _, tc := range vectors.PublishAsModule {
		t.Run(tc.Name, func(t *testing.T) {
			checkVerdict(t, MayPublishAsModule(tc.ModuleID, tc.Provenance, tc.Type), tc.Verdict)
		})
	}
	for _, tc := range vectors.AlertTaxonomy {
		t.Run(tc.Name, func(t *testing.T) {
			if got := IsDefaultAlertTaxonomy(tc.Entry); got != tc.Default {
				t.Fatalf("IsDefaultAlertTaxonomy(%q) = %v; want %v", tc.Entry, got, tc.Default)
			}
		})
	}
	for _, tc := range vectors.Patterns {
		t.Run("pattern "+tc.Subject, func(t *testing.T) {
			if got := IsPattern(tc.Subject); got != tc.Pattern {
				t.Fatalf("IsPattern(%q) = %v; want %v", tc.Subject, got, tc.Pattern)
			}
		})
	}
}

func TestStaticCatalogHoldsEveryStaticEntry(t *testing.T) {
	if got, want := len(StaticCatalog().entries), len(staticEntries()); got != want {
		t.Fatalf("the static catalog holds %d entries of %d", got, want)
	}
}
