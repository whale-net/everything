package main

import (
	"strings"
	"sync"
)

// wireName is a sensor name as it reads back from a routing key: the MQTT
// plugin turns '/' into '.', so the two cannot be told apart.
func wireName(name string) string {
	return strings.ReplaceAll(name, "/", ".")
}

// SensorInfo holds the DB IDs needed to write a sensor_reading row.
//
// No region here, deliberately: a reading's region_id is resolved from
// sensor.region_id at insert time (Repository.InsertReading's INSERT ...
// SELECT) -- the sensor's *current* placement -- so a PlaceSensor move
// attributes subsequent readings immediately without waiting for the next
// manifest (FR8/FR9). A manifest-time cached region would lag behind the
// placement until the board re-reported it.
type SensorInfo struct {
	SensorID int64
	BoardID  int64
}

// SensorCache is an in-memory lookup of registered sensors, keyed by
// device_id → sensor_name → SensorInfo. Also tracks the latest accepted
// config version per device so readings can be stamped at write time.
type SensorCache struct {
	mu             sync.RWMutex
	devices        map[string]map[string]SensorInfo // device_id → name → info
	configVersions map[string]int64                 // device_id → latest accepted version
}

func NewSensorCache() *SensorCache {
	return &SensorCache{
		devices:        make(map[string]map[string]SensorInfo),
		configVersions: make(map[string]int64),
	}
}

// Load bulk-populates the sensor entries, typically called at startup from a DB snapshot.
func (c *SensorCache) Load(entries map[string]map[string]SensorInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for deviceID, sensors := range entries {
		if c.devices[deviceID] == nil {
			c.devices[deviceID] = make(map[string]SensorInfo)
		}
		for name, info := range sensors {
			c.devices[deviceID][wireName(name)] = info
		}
	}
}

// LoadConfigVersions bulk-populates config version entries at startup.
func (c *SensorCache) LoadConfigVersions(versions map[string]int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for deviceID, v := range versions {
		c.configVersions[deviceID] = v
	}
}

// Set registers or updates a sensor entry for a device.
func (c *SensorCache) Set(deviceID, sensorName string, info SensorInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.devices[deviceID] == nil {
		c.devices[deviceID] = make(map[string]SensorInfo)
	}
	c.devices[deviceID][wireName(sensorName)] = info
}

// Get returns the SensorInfo for a sensor, and whether it was found.
func (c *SensorCache) Get(deviceID, sensorName string) (SensorInfo, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	sensors, ok := c.devices[deviceID]
	if !ok {
		return SensorInfo{}, false
	}
	info, ok := sensors[wireName(sensorName)]
	return info, ok
}

// SetConfigVersion records the latest accepted config version for a device.
func (c *SensorCache) SetConfigVersion(deviceID string, version int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.configVersions[deviceID] = version
}

// GetConfigVersion returns the latest accepted config version for a device,
// and whether one has been recorded. Returns (0, false) if no config has been
// pushed and accepted for this device.
func (c *SensorCache) GetConfigVersion(deviceID string) (int64, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	v, ok := c.configVersions[deviceID]
	return v, ok
}
