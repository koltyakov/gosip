package cpass

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"

	"github.com/denisbrodbeck/machineid" // ToDo: port cpass's implementation
)

// Machine ID is resolved once per process: on some platforms (e.g. macOS) it
// requires spawning a subprocess, and the value doesn't change at runtime.
type machineIDCache struct {
	mu sync.Mutex
	id string
}

var localID machineIDCache

func (c *machineIDCache) read(lookup func() (string, error)) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.id == "" {
		id, err := lookup()
		if err != nil {
			return "", err
		}
		c.id = strings.ToLower(id)
	}
	return c.id, nil
}

func getMachineID(original bool) (string, error) {
	machineID, err := localID.read(machineid.ID)
	if err != nil {
		return "", err
	}
	if !original {
		hasher := sha256.New()
		hasher.Write([]byte(machineID))
		machineID = hex.EncodeToString(hasher.Sum(nil))
	}
	return machineID, nil
}
