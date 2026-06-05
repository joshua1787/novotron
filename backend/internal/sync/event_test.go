package sync

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestDecodeEventAcceptsLastThreeSchemaVersions(t *testing.T) {
	registry := NewDecoderRegistry()
	for version := 2; version <= 4; version++ {
		if err := registry.Register("bill_opened", version, DecodeJSONPayload[testBillOpenedPayload]); err != nil {
			t.Fatalf("Register version %d: %v", version, err)
		}
	}

	envelope := testEnvelope(t, 2)
	decoded, err := registry.DecodeEvent(envelope)
	if err != nil {
		t.Fatalf("DecodeEvent v(N-2): %v", err)
	}

	payload, ok := decoded.Payload.(testBillOpenedPayload)
	if !ok {
		t.Fatalf("payload type = %T, want testBillOpenedPayload", decoded.Payload)
	}
	if payload.BillID != "bill_123" {
		t.Fatalf("BillID = %q, want bill_123", payload.BillID)
	}
	if decoded.Envelope.Type != "BILL_OPENED" {
		t.Fatalf("Type = %q, want BILL_OPENED", decoded.Envelope.Type)
	}
}

func TestDecodeEventRejectsOlderSchemaWithForceUpgrade(t *testing.T) {
	registry := NewDecoderRegistry()
	for version := 2; version <= 4; version++ {
		if err := registry.Register("BILL_OPENED", version, DecodeJSONPayload[testBillOpenedPayload]); err != nil {
			t.Fatalf("Register version %d: %v", version, err)
		}
	}

	_, err := registry.DecodeEvent(testEnvelope(t, 1))
	if !errors.Is(err, ErrForceUpgrade) {
		t.Fatalf("DecodeEvent v(N-3) error = %v, want ErrForceUpgrade", err)
	}
}

type testBillOpenedPayload struct {
	BillID string `json:"bill_id"`
	Note   string `json:"note,omitempty"`
}

func testEnvelope(t *testing.T, schemaVersion int) Envelope {
	t.Helper()

	payload, err := json.Marshal(testBillOpenedPayload{
		BillID: "bill_123",
		Note:   "additive field",
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	return Envelope{
		EventID:       "event_123",
		DeviceID:      "device_456",
		LocalSeq:      7,
		ClientTS:      time.Date(2026, time.June, 6, 11, 0, 0, 0, time.UTC),
		Type:          "bill_opened",
		SchemaVersion: schemaVersion,
		Payload:       payload,
	}
}
