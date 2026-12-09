package cpass

import (
	"errors"
	"testing"
)

func TestGetMachineID(t *testing.T) {
	machineID, err := getMachineID(true)
	if err != nil {
		t.Error(err)
	}
	if machineID == "" {
		t.Error("got empty machine id")
	}
}

func TestMachineIDRetriesAfterFailure(t *testing.T) {
	var c machineIDCache
	transient := errors.New("temporarily unavailable")
	if _, err := c.read(func() (string, error) { return "", transient }); !errors.Is(err, transient) {
		t.Fatal(err)
	}
	if id, err := c.read(func() (string, error) { return "Success", nil }); id != "success" || err != nil {
		t.Fatalf("%q %v", id, err)
	}
	if id, err := c.read(nil); id != "success" || err != nil {
		t.Fatalf("%q %v", id, err)
	}
}
