package services

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"

	client "github.com/wolfymaster/woofx3/clients/db"
	"github.com/wolfymaster/woofx3/db/app/secrets"
	"github.com/wolfymaster/woofx3/db/app/workers"
	"github.com/wolfymaster/woofx3/db/database/models"
)

// memorySettingRepo is an in-memory ModuleSettingRepository keyed like the
// real table's (module_id, key) unique constraint.
type memorySettingRepo struct {
	rows map[string]models.ModuleSetting
}

func newMemorySettingRepo() *memorySettingRepo {
	return &memorySettingRepo{rows: map[string]models.ModuleSetting{}}
}

func (r *memorySettingRepo) ListByModule(ctx context.Context, moduleID string) ([]models.ModuleSetting, error) {
	out := []models.ModuleSetting{}
	for _, row := range r.rows {
		if row.ModuleID == moduleID {
			out = append(out, row)
		}
	}
	return out, nil
}

func (r *memorySettingRepo) Upsert(ctx context.Context, s models.ModuleSetting) error {
	r.rows[s.ModuleID+"\x00"+s.Key] = s
	return nil
}

func (r *memorySettingRepo) UpsertDefault(ctx context.Context, moduleID, key, value, valueType string) error {
	id := moduleID + "\x00" + key
	if _, ok := r.rows[id]; !ok {
		r.rows[id] = models.ModuleSetting{ModuleID: moduleID, Key: key, Value: value, ValueType: valueType}
	}
	return nil
}

func (r *memorySettingRepo) CompareAndSet(ctx context.Context, moduleID, key, expected, value string) (bool, error) {
	id := moduleID + "\x00" + key
	row, ok := r.rows[id]
	if !ok || row.Value != expected {
		return false, nil
	}
	row.Value = value
	r.rows[id] = row
	return true, nil
}

func newSettingService(t *testing.T) (*ModuleSettingService, *memorySettingRepo) {
	t.Helper()
	box, err := secrets.NewBox(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		t.Fatalf("NewBox: %v", err)
	}
	repo := newMemorySettingRepo()
	return NewModuleSettingService(repo, box, nil), repo
}

type recordingPublisher struct {
	published []workers.PublishOptions
}

func (p *recordingPublisher) Publish(ctx context.Context, opts workers.PublishOptions) error {
	p.published = append(p.published, opts)
	return nil
}

func register(t *testing.T, s *ModuleSettingService, key, valueType string) {
	t.Helper()
	_, err := s.RegisterModuleSettings(context.Background(), &client.RegisterModuleSettingsRequest{
		ModuleId: "example_store",
		Settings: []*client.ManifestSettingInput{{Key: key, Value: "", ValueType: valueType}},
	})
	if err != nil {
		t.Fatalf("RegisterModuleSettings: %v", err)
	}
}

func set(t *testing.T, s *ModuleSettingService, key, value, valueType string) *client.ModuleSettingRecord {
	t.Helper()
	record, err := s.SetModuleSetting(context.Background(), &client.SetModuleSettingRequest{
		ModuleId: "example_store", Key: key, Value: value, ValueType: valueType,
	})
	if err != nil {
		t.Fatalf("SetModuleSetting: %v", err)
	}
	return record
}

func listed(t *testing.T, s *ModuleSettingService, key string) *client.ModuleSettingRecord {
	t.Helper()
	resp, err := s.ListModuleSettings(context.Background(), &client.ListModuleSettingsRequest{ModuleId: "example_store"})
	if err != nil {
		t.Fatalf("ListModuleSettings: %v", err)
	}
	for _, record := range resp.Settings {
		if record.Key == key {
			return record
		}
	}
	t.Fatalf("setting %q not listed", key)
	return nil
}

func secretValues(t *testing.T, s *ModuleSettingService) map[string]string {
	t.Helper()
	resp, err := s.GetModuleSecretValues(context.Background(), &client.GetModuleSecretValuesRequest{ModuleId: "example_store"})
	if err != nil {
		t.Fatalf("GetModuleSecretValues: %v", err)
	}
	return resp.Values
}

func stored(repo *memorySettingRepo, key string) models.ModuleSetting {
	return repo.rows["example_store\x00"+key]
}

func TestSecretSettingIsSealedAtRestAndMaskedOnRead(t *testing.T) {
	s, repo := newSettingService(t)
	register(t, s, "webhookSecret", SecretSettingType)

	record := set(t, s, "webhookSecret", "s3cr3t", SecretSettingType)

	if record.Value != "" || !record.IsSet {
		t.Errorf("set response = value %q, isSet %v", record.Value, record.IsSet)
	}
	if raw := stored(repo, "webhookSecret").Value; !strings.HasPrefix(raw, "v1:") || strings.Contains(raw, "s3cr3t") {
		t.Errorf("stored value = %q", raw)
	}
	if listed := listed(t, s, "webhookSecret"); listed.Value != "" || !listed.IsSet {
		t.Errorf("listed = value %q, isSet %v", listed.Value, listed.IsSet)
	}
	if got := secretValues(t, s)["webhookSecret"]; got != "s3cr3t" {
		t.Errorf("secret value = %q", got)
	}
}

func TestClearingASecretLeavesItUnset(t *testing.T) {
	s, _ := newSettingService(t)
	register(t, s, "webhookSecret", SecretSettingType)
	set(t, s, "webhookSecret", "s3cr3t", SecretSettingType)

	set(t, s, "webhookSecret", "", SecretSettingType)

	if listed(t, s, "webhookSecret").IsSet {
		t.Error("a cleared secret must read as unset")
	}
	if _, ok := secretValues(t, s)["webhookSecret"]; ok {
		t.Error("a cleared secret must not be returned")
	}
}

func TestSetCannotTurnASecretIntoPlainText(t *testing.T) {
	s, repo := newSettingService(t)
	register(t, s, "webhookSecret", SecretSettingType)

	set(t, s, "webhookSecret", "s3cr3t", "text")

	row := stored(repo, "webhookSecret")
	if row.ValueType != SecretSettingType || strings.Contains(row.Value, "s3cr3t") {
		t.Errorf("stored row = %+v", row)
	}
}

func TestPlainSettingsAreReturnedAsIs(t *testing.T) {
	s, _ := newSettingService(t)
	register(t, s, "clientId", "text")
	set(t, s, "clientId", "abc", "text")

	if record := listed(t, s, "clientId"); record.Value != "abc" || !record.IsSet {
		t.Errorf("listed = value %q, isSet %v", record.Value, record.IsSet)
	}
	if _, ok := secretValues(t, s)["clientId"]; ok {
		t.Error("a plain setting is not a secret value")
	}
}

func TestRegisterSealsASettingThatBecomesSecret(t *testing.T) {
	s, repo := newSettingService(t)
	register(t, s, "apiKey", "text")
	set(t, s, "apiKey", "abc", "text")

	register(t, s, "apiKey", SecretSettingType)

	row := stored(repo, "apiKey")
	if row.ValueType != SecretSettingType || strings.Contains(row.Value, "abc") {
		t.Errorf("stored row = %+v", row)
	}
	if got := secretValues(t, s)["apiKey"]; got != "abc" {
		t.Errorf("secret value = %q", got)
	}
}

func TestRegisterClearsASecretThatBecomesPlain(t *testing.T) {
	s, repo := newSettingService(t)
	register(t, s, "apiKey", SecretSettingType)
	set(t, s, "apiKey", "abc", SecretSettingType)

	register(t, s, "apiKey", "text")

	if row := stored(repo, "apiKey"); row.ValueType != "text" || row.Value != "" {
		t.Errorf("stored row = %+v", row)
	}
}

func TestRegisterKeepsAValueWhoseTypeIsUnchanged(t *testing.T) {
	s, repo := newSettingService(t)
	register(t, s, "clientId", "text")
	set(t, s, "clientId", "abc", "text")

	register(t, s, "clientId", "text")

	if row := stored(repo, "clientId"); row.Value != "abc" {
		t.Errorf("stored row = %+v", row)
	}
}

func TestSettingWriteIsAnnouncedWithoutItsValue(t *testing.T) {
	box, err := secrets.NewBox(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		t.Fatalf("NewBox: %v", err)
	}
	publisher := &recordingPublisher{}
	s := NewModuleSettingService(newMemorySettingRepo(), box, publisher)
	register(t, s, "password", SecretSettingType)

	set(t, s, "password", "s3cr3t", SecretSettingType)

	if len(publisher.published) != 1 {
		t.Fatalf("published %d events, want 1", len(publisher.published))
	}
	event := publisher.published[0]
	if event.EntityType != "module.setting" || event.Operation != "updated" {
		t.Errorf("event = %s.%s", event.EntityType, event.Operation)
	}
	data, ok := event.Data.(map[string]string)
	if !ok {
		t.Fatalf("data = %T", event.Data)
	}
	if data["moduleId"] != "example_store" || data["key"] != "password" || len(data) != 2 {
		t.Errorf("data = %v", data)
	}
}

func TestRegisteringSettingsAnnouncesNothing(t *testing.T) {
	box, err := secrets.NewBox(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		t.Fatalf("NewBox: %v", err)
	}
	publisher := &recordingPublisher{}
	s := NewModuleSettingService(newMemorySettingRepo(), box, publisher)

	register(t, s, "host", "text")

	if len(publisher.published) != 0 {
		t.Errorf("published %d events on register, want 0", len(publisher.published))
	}
}

func compareAndSet(t *testing.T, s *ModuleSettingService, key, expected, value string) *client.CompareAndSetModuleSettingResponse {
	t.Helper()
	resp, err := s.CompareAndSetModuleSetting(context.Background(), &client.CompareAndSetModuleSettingRequest{
		ModuleId: "example_store", Key: key, ExpectedValue: expected, Value: value,
	})
	if err != nil {
		t.Fatalf("CompareAndSetModuleSetting: %v", err)
	}
	return resp
}

func TestCompareAndSetSwapsAndAnswersWithTheWrittenValue(t *testing.T) {
	box, err := secrets.NewBox(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		t.Fatalf("NewBox: %v", err)
	}
	publisher := &recordingPublisher{}
	s := NewModuleSettingService(newMemorySettingRepo(), box, publisher)
	register(t, s, "items", "list")
	set(t, s, "items", "[]", "list")
	publisher.published = nil

	resp := compareAndSet(t, s, "items", "[]", `[{"label":"Pizza"}]`)

	if !resp.Swapped || resp.Current.GetValue() != `[{"label":"Pizza"}]` || resp.Current.GetValueType() != "list" {
		t.Errorf("response = %+v", resp)
	}
	if len(publisher.published) != 1 {
		t.Errorf("published %d events, want 1", len(publisher.published))
	}
}

func TestCompareAndSetRefusalAnswersWithTheStoredValue(t *testing.T) {
	box, err := secrets.NewBox(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		t.Fatalf("NewBox: %v", err)
	}
	publisher := &recordingPublisher{}
	s := NewModuleSettingService(newMemorySettingRepo(), box, publisher)
	register(t, s, "items", "list")
	set(t, s, "items", `[{"label":"Tacos"}]`, "list")
	publisher.published = nil

	resp := compareAndSet(t, s, "items", "[]", `[{"label":"Pizza"}]`)

	if resp.Swapped || resp.Current.GetValue() != `[{"label":"Tacos"}]` {
		t.Errorf("response = %+v", resp)
	}
	if len(publisher.published) != 0 {
		t.Errorf("published %d events for a refused write, want 0", len(publisher.published))
	}
}

func TestCompareAndSetOfAnUnknownSettingIsRefused(t *testing.T) {
	s, _ := newSettingService(t)

	resp := compareAndSet(t, s, "missing", "", "x")

	if resp.Swapped || resp.Current != nil {
		t.Errorf("response = %+v", resp)
	}
}

func TestCompareAndSetRefusesASecret(t *testing.T) {
	s, _ := newSettingService(t)
	register(t, s, "password", SecretSettingType)

	_, err := s.CompareAndSetModuleSetting(context.Background(), &client.CompareAndSetModuleSettingRequest{
		ModuleId: "example_store", Key: "password", ExpectedValue: "", Value: "guess",
	})

	if err == nil {
		t.Fatal("compare-and-set of a secret succeeded")
	}
}
