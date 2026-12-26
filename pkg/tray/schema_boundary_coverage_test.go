package tray

import (
	"errors"
	"strings"
	"sync"
	"testing"
)

func TestValidateTrayConfig_CompileMarshalAndUnmarshalErrors(t *testing.T) {
	origSchemaJSON := traySchemaJSON
	origMarshal := trayMarshalJSON
	origUnmarshal := trayUnmarshalJSON
	t.Cleanup(func() {
		traySchemaJSON = origSchemaJSON
		traySchemaOnce = sync.Once{}
		traySchema = nil
		traySchemaErr = nil
		trayMarshalJSON = origMarshal
		trayUnmarshalJSON = origUnmarshal
	})

	validCfg := &Config{
		Version: 1,
		Entries: []Entry{{Name: "status", Argv: []string{"system", "status"}}},
	}

	// 1. Corrupt embedded schema JSON triggers compile error path.
	traySchemaOnce = sync.Once{}
	traySchema = nil
	traySchemaErr = nil
	traySchemaJSON = []byte("{not-valid-json-schema")
	if err := validateTrayConfig(validCfg); err == nil || !strings.Contains(err.Error(), "compile tray JSON Schema") {
		t.Fatalf("expected schema compile error, got: %v", err)
	}

	// Restore valid embedded schema for subsequent marshal/unmarshal tests.
	traySchemaJSON = origSchemaJSON
	traySchemaOnce = sync.Once{}
	traySchema = nil
	traySchemaErr = nil

	// 2. JSON marshal failure propagates cleanly.
	trayMarshalJSON = func(any) ([]byte, error) {
		return nil, errors.New("marshal boom")
	}
	if err := validateTrayConfig(validCfg); err == nil || !strings.Contains(err.Error(), "tray config json encode") {
		t.Fatalf("expected json encode error, got: %v", err)
	}
	trayMarshalJSON = origMarshal

	// 3. JSON unmarshal failure propagates cleanly.
	trayUnmarshalJSON = func([]byte, any) error {
		return errors.New("unmarshal boom")
	}
	if err := validateTrayConfig(validCfg); err == nil || !strings.Contains(err.Error(), "tray config json decode") {
		t.Fatalf("expected json decode error, got: %v", err)
	}
	trayUnmarshalJSON = origUnmarshal

	// 4. Valid config still validates cleanly after restoration.
	if err := validateTrayConfig(validCfg); err != nil {
		t.Fatalf("expected restored schema validation to succeed, got: %v", err)
	}
}
