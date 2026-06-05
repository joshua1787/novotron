package sync

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// ForceUpgradeSignal tells a device its event protocol is too old to sync safely.
	ForceUpgradeSignal = "FORCE_UPGRADE"
	// SupportedSchemaVersionWindow is the number of schema versions accepted per event type.
	SupportedSchemaVersionWindow = 3
)

var (
	// ErrForceUpgrade marks payload schema versions older than the supported window.
	ErrForceUpgrade = errors.New(ForceUpgradeSignal)
	// ErrUnknownEventType means no decoders are registered for the event type.
	ErrUnknownEventType = errors.New("unknown event type")
	// ErrUnsupportedSchemaVersion means the event version is not registered in the supported window.
	ErrUnsupportedSchemaVersion = errors.New("unsupported schema version")
)

// Envelope is the offline device event contract accepted by sync ingest.
type Envelope struct {
	EventID       string          `json:"event_id"`
	DeviceID      string          `json:"device_id"`
	LocalSeq      int64           `json:"local_seq"`
	ClientTS      time.Time       `json:"client_ts"`
	Type          string          `json:"type"`
	SchemaVersion int             `json:"schema_version"`
	Payload       json.RawMessage `json:"payload"`
}

// DecodedEvent is an envelope paired with its typed payload.
type DecodedEvent struct {
	Envelope Envelope
	Payload  any
}

// PayloadDecoder converts an additive event payload into its typed representation.
type PayloadDecoder func(json.RawMessage) (any, error)

// DecoderRegistry stores per-type, per-version payload decoders.
type DecoderRegistry struct {
	decoders map[string]map[int]PayloadDecoder
}

var defaultRegistry = NewDecoderRegistry()

// NewDecoderRegistry creates an empty event decoder registry.
func NewDecoderRegistry() *DecoderRegistry {
	return &DecoderRegistry{
		decoders: map[string]map[int]PayloadDecoder{},
	}
}

// RegisterDecoder registers a decoder in the package default registry.
func RegisterDecoder(eventType string, schemaVersion int, decoder PayloadDecoder) error {
	return defaultRegistry.Register(eventType, schemaVersion, decoder)
}

// DecodeEvent decodes an event using the package default registry.
func DecodeEvent(envelope Envelope) (DecodedEvent, error) {
	return defaultRegistry.DecodeEvent(envelope)
}

// Register stores a decoder for one event type and schema version.
func (r *DecoderRegistry) Register(eventType string, schemaVersion int, decoder PayloadDecoder) error {
	if r == nil {
		return fmt.Errorf("decoder registry is nil")
	}
	eventType = normalizeEventType(eventType)
	if eventType == "" {
		return fmt.Errorf("event type is required")
	}
	if schemaVersion <= 0 {
		return fmt.Errorf("schema version must be positive")
	}
	if decoder == nil {
		return fmt.Errorf("payload decoder is required")
	}
	if r.decoders == nil {
		r.decoders = map[string]map[int]PayloadDecoder{}
	}
	if r.decoders[eventType] == nil {
		r.decoders[eventType] = map[int]PayloadDecoder{}
	}
	r.decoders[eventType][schemaVersion] = decoder

	return nil
}

// DecodeEvent validates the envelope and decodes its payload.
func (r *DecoderRegistry) DecodeEvent(envelope Envelope) (DecodedEvent, error) {
	if r == nil {
		return DecodedEvent{}, fmt.Errorf("decoder registry is nil")
	}
	if err := envelope.Validate(); err != nil {
		return DecodedEvent{}, err
	}

	eventType := normalizeEventType(envelope.Type)
	versions := r.decoders[eventType]
	if len(versions) == 0 {
		return DecodedEvent{}, fmt.Errorf("%w: %s", ErrUnknownEventType, eventType)
	}

	latest := latestSchemaVersion(versions)
	minimum := latest - SupportedSchemaVersionWindow + 1
	if envelope.SchemaVersion < minimum {
		return DecodedEvent{}, fmt.Errorf("%w: %s version %d is older than minimum %d", ErrForceUpgrade, eventType, envelope.SchemaVersion, minimum)
	}

	decoder, ok := versions[envelope.SchemaVersion]
	if !ok || decoder == nil {
		return DecodedEvent{}, fmt.Errorf("%w: %s version %d", ErrUnsupportedSchemaVersion, eventType, envelope.SchemaVersion)
	}

	payload, err := decoder(envelope.Payload)
	if err != nil {
		return DecodedEvent{}, fmt.Errorf("decode %s v%d payload: %w", eventType, envelope.SchemaVersion, err)
	}

	envelope.Type = eventType
	return DecodedEvent{
		Envelope: envelope,
		Payload:  payload,
	}, nil
}

// Validate checks the stable event envelope fields before payload decoding.
func (e Envelope) Validate() error {
	if strings.TrimSpace(e.EventID) == "" {
		return fmt.Errorf("event_id is required")
	}
	if strings.TrimSpace(e.DeviceID) == "" {
		return fmt.Errorf("device_id is required")
	}
	if e.LocalSeq <= 0 {
		return fmt.Errorf("local_seq must be positive")
	}
	if e.ClientTS.IsZero() {
		return fmt.Errorf("client_ts is required")
	}
	if normalizeEventType(e.Type) == "" {
		return fmt.Errorf("type is required")
	}
	if e.SchemaVersion <= 0 {
		return fmt.Errorf("schema_version must be positive")
	}
	if len(e.Payload) == 0 {
		return fmt.Errorf("payload is required")
	}

	return nil
}

// DecodeJSONPayload decodes a JSON payload into a strongly typed value.
func DecodeJSONPayload[T any](payload json.RawMessage) (any, error) {
	var decoded T
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return nil, err
	}

	return decoded, nil
}

func normalizeEventType(eventType string) string {
	return strings.ToUpper(strings.TrimSpace(eventType))
}

func latestSchemaVersion(versions map[int]PayloadDecoder) int {
	latest := 0
	for version := range versions {
		if version > latest {
			latest = version
		}
	}

	return latest
}
