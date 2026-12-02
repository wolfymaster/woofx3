package cloudevents

import (
	"encoding/json"
	"testing"
	"time"

	ce "github.com/cloudevents/sdk-go/v2"
)

func TestWorkflow_NewWorkflowChangeEvent(t *testing.T) {
	entityID := "workflow-123"
	source := "/woofx3/workflow"

	// Create a new workflow change event
	evt, err := WorkflowEvent.WorkflowChangeEvent(OperationCreated, entityID, source)
	if err != nil {
		t.Fatalf("Failed to create workflow change event: %v", err)
	}
	if evt == nil {
		t.Fatal("Expected non-nil event, got nil")
	}

	// Verify the correct type returned for the event
	expectedType := "woofx3.workflow.created"
	if evt.Type() != expectedType {
		t.Errorf("Expected event type %q, got %q", expectedType, evt.Type())
	}

	// Verify source
	if evt.Source() != source {
		t.Errorf("Expected source %q, got %q", source, evt.Source())
	}

	// Verify we can call MarshalJSON (encode) on the event
	jsonBytes, err := evt.MarshalJSON()
	if err != nil {
		t.Fatalf("Failed to marshal event to JSON: %v", err)
	}
	if len(jsonBytes) == 0 {
		t.Fatal("Expected non-empty JSON bytes, got empty")
	}

	// Verify that the correct json string is returned
	var jsonMap map[string]interface{}
	if err := json.Unmarshal(jsonBytes, &jsonMap); err != nil {
		t.Fatalf("Failed to unmarshal JSON: %v", err)
	}

	if jsonMap["type"] != expectedType {
		t.Errorf("Expected JSON type %q, got %q", expectedType, jsonMap["type"])
	}

	if jsonMap["source"] != source {
		t.Errorf("Expected JSON source %q, got %q", source, jsonMap["source"])
	}

	// Verify data field
	data, ok := jsonMap["data"].(map[string]interface{})
	if !ok {
		t.Fatal("Expected data field in JSON, got nil or wrong type")
	}

	if data["operation"] != OperationCreated {
		t.Errorf("Expected JSON extension %q=%q, got %v", "operation", OperationCreated, data["operation"])
	}

	if data["workflowId"] != entityID {
		t.Errorf("Expected JSON data %q=%q, got %v", "workflowId", entityID, data["workflowId"])
	}
}

func TestWorkflow_ParseWorkflowChangeEvent(t *testing.T) {
	entityID := "workflow-456"
	source := "/woofx3/workflow"

	// Create a new workflow change event
	originalEvt, err := WorkflowEvent.WorkflowChangeEvent(OperationUpdated, entityID, source)
	if err != nil {
		t.Fatalf("Failed to create workflow change event: %v", err)
	}

	// Marshal it to bytes
	messageBytes, err := originalEvt.MarshalJSON()
	if err != nil {
		t.Fatalf("Failed to marshal event to bytes: %v", err)
	}

	// Parse it back from bytes
	var parsedEvt WorkflowChangeEvent
	err = parsedEvt.Decode(messageBytes)
	if err != nil {
		t.Fatalf("Failed to parse event from bytes: %v", err)
	}

	// Verify that we can call evt.Type() and get the correct value
	expectedType := "woofx3.workflow.updated"
	if parsedEvt.Type() != expectedType {
		t.Errorf("Expected parsed event type %q, got %q", expectedType, parsedEvt.Type())
	}

	// Verify source
	if parsedEvt.Source() != source {
		t.Errorf("Expected parsed event source %q, got %q", source, parsedEvt.Source())
	}

	changeData, err := parsedEvt.Data()
	if err != nil {
		t.Fatalf("Failed to get workflow change data: %v", err)
	}

	if changeData.Operation != OperationUpdated {
		t.Errorf("Expected change data operation %q, got %q", OperationUpdated, changeData.Operation)
	}

	if changeData.WorkflowID != entityID {
		t.Errorf("Expected change data WorkflowID %q, got %q", entityID, changeData.WorkflowID)
	}

	// Verify helper methods
	if !changeData.IsUpdated() {
		t.Error("Expected IsUpdated() to return true")
	}
	if changeData.IsCreated() {
		t.Error("Expected IsCreated() to return false")
	}
	if changeData.IsDeleted() {
		t.Error("Expected IsDeleted() to return false")
	}
	if !changeData.IsCreateOrUpdate() {
		t.Error("Expected IsCreateOrUpdate() to return true")
	}
}

func TestWorkflow_ParseWorkflowChangeEventWithSubject(t *testing.T) {
	entityID := "workflow-789"
	source := "/woofx3/workflow"
	subject := "db.workflow.updated"

	// Create a new workflow change event
	evt, err := WorkflowEvent.WorkflowChangeEvent(OperationUpdated, entityID, source)
	if err != nil {
		t.Fatalf("Failed to create workflow change event: %v", err)
	}

	// Set a subject
	evt.SetSubject(subject)

	// Marshal and parse it back
	messageBytes, err := evt.MarshalJSON()
	if err != nil {
		t.Fatalf("Failed to marshal event: %v", err)
	}

	var parsedEvt WorkflowChangeEvent
	err = parsedEvt.Decode(messageBytes)
	if err != nil {
		t.Fatalf("Failed to parse event: %v", err)
	}

	// Verify that we can call evt.Subject() and get the correct value
	if parsedEvt.Subject() != subject {
		t.Errorf("Expected parsed event subject %q, got %q", subject, parsedEvt.Subject())
	}
}

func TestWorkflow_WorkflowChangeDataHelpers(t *testing.T) {
	// Test IsCreated
	createdData := WorkflowChangeData{Operation: OperationCreated}
	if !createdData.IsCreated() {
		t.Error("Expected IsCreated() to return true for created operation")
	}
	if createdData.IsUpdated() {
		t.Error("Expected IsUpdated() to return false for created operation")
	}
	if createdData.IsDeleted() {
		t.Error("Expected IsDeleted() to return false for created operation")
	}
	if !createdData.IsCreateOrUpdate() {
		t.Error("Expected IsCreateOrUpdate() to return true for created operation")
	}

	// Test IsUpdated
	updatedData := WorkflowChangeData{Operation: OperationUpdated}
	if updatedData.IsCreated() {
		t.Error("Expected IsCreated() to return false for updated operation")
	}
	if !updatedData.IsUpdated() {
		t.Error("Expected IsUpdated() to return true for updated operation")
	}
	if updatedData.IsDeleted() {
		t.Error("Expected IsDeleted() to return false for updated operation")
	}
	if !updatedData.IsCreateOrUpdate() {
		t.Error("Expected IsCreateOrUpdate() to return true for updated operation")
	}

	// Test IsDeleted
	deletedData := WorkflowChangeData{Operation: OperationDeleted}
	if deletedData.IsCreated() {
		t.Error("Expected IsCreated() to return false for deleted operation")
	}
	if deletedData.IsUpdated() {
		t.Error("Expected IsUpdated() to return false for deleted operation")
	}
	if !deletedData.IsDeleted() {
		t.Error("Expected IsDeleted() to return true for deleted operation")
	}
	if deletedData.IsCreateOrUpdate() {
		t.Error("Expected IsCreateOrUpdate() to return false for deleted operation")
	}
}

// TestWorkflow_DataReadsFromExtensions covers the producer style used by db's
// generic worker publisher (db/app/workers/publisher_worker.go), which carries
// `operation` / `entityid` as CloudEvent extensions and uses the data payload
// for the row body itself. The consumer must source operation/workflowID from
// extensions when the data fields are empty.
func TestWorkflow_DataReadsFromExtensions(t *testing.T) {
	workflowID := "workflow-456"

	rawEvt := ce.NewEvent()
	rawEvt.SetID("event-1")
	rawEvt.SetSource("db-proxy")
	rawEvt.SetType("workflow.updated")
	rawEvt.SetTime(time.Now())
	rawEvt.SetExtension("operation", OperationUpdated)
	rawEvt.SetExtension("entityid", workflowID)
	rowPayload := map[string]any{
		"id":      workflowID,
		"name":    "Some Workflow",
		"enabled": true,
	}
	if err := rawEvt.SetData(ce.ApplicationJSON, rowPayload); err != nil {
		t.Fatalf("SetData: %v", err)
	}

	bytes, err := json.Marshal(rawEvt)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	var parsed WorkflowChangeEvent
	if err := parsed.Decode(bytes); err != nil {
		t.Fatalf("Decode: %v", err)
	}

	data, err := parsed.Data()
	if err != nil {
		t.Fatalf("Data: %v", err)
	}
	if data.Operation != OperationUpdated {
		t.Errorf("Operation = %q, want %q (must come from extensions when not in data)",
			data.Operation, OperationUpdated)
	}
	if data.WorkflowID != workflowID {
		t.Errorf("WorkflowID = %q, want %q (must come from extensions when not in data)",
			data.WorkflowID, workflowID)
	}
	if !data.IsUpdated() {
		t.Error("IsUpdated() = false; want true")
	}
}

// outboxWorkflowEnvelope reproduces the db outbox publisher's marshal path:
// the SDK encodes the event, then specversion is overwritten with the 1.0.0
// every bus contract names.
func outboxWorkflowEnvelope(t *testing.T, operation string) []byte {
	t.Helper()
	evt := ce.NewEvent()
	evt.SetID("e1")
	evt.SetSource("db-proxy")
	evt.SetType("db.workflow." + operation)
	evt.SetTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	evt.SetExtension("entityid", "wf-1")
	evt.SetExtension("operation", operation)
	if err := evt.SetData(ce.ApplicationJSON, map[string]any{"id": "wf-1"}); err != nil {
		t.Fatalf("SetData: %v", err)
	}
	encoded, err := json.Marshal(evt)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &envelope); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	envelope["specversion"] = json.RawMessage(`"1.0.0"`)
	wire, err := json.Marshal(envelope)
	if err != nil {
		t.Fatalf("Marshal envelope: %v", err)
	}
	return wire
}

func TestWorkflow_DecodeOutboxSpecVersion100(t *testing.T) {
	for _, operation := range []string{OperationCreated, OperationUpdated, OperationDeleted} {
		t.Run(operation, func(t *testing.T) {
			var parsed WorkflowChangeEvent
			if err := parsed.Decode(outboxWorkflowEnvelope(t, operation)); err != nil {
				t.Fatalf("Decode: %v", err)
			}
			data, err := parsed.Data()
			if err != nil {
				t.Fatalf("Data: %v", err)
			}
			if data.Operation != operation || data.WorkflowID != "wf-1" {
				t.Fatalf("Data = %+v, want operation %q workflow wf-1", data, operation)
			}
		})
	}
}

func TestMessageBus_DecodeSpecVersion100(t *testing.T) {
	wire := []byte(`{"specversion":"1.0.0","id":"r1","source":"x","type":"t","data":{"subjects":["a"]}}`)
	var req MessageBusRequest
	if err := req.Decode(wire); err != nil {
		t.Fatalf("request Decode: %v", err)
	}
	var resp MessageBusResponse
	if err := resp.Decode(wire); err != nil {
		t.Fatalf("response Decode: %v", err)
	}
}
