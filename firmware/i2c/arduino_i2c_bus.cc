// ArduinoI2CBus — Wire-based I2C implementation.
// This file calls Arduino Wire APIs; only compiled for device targets.

#include "firmware/i2c/arduino_i2c_bus.h"

#include <Arduino.h>
#include <Wire.h>
#include <driver/gpio.h>
#include <cstdint>

#include "pw_status/status.h"

namespace firmware {

namespace {

// Wire.endTransmission() return codes:
//   0 — success
//   1 — data too long for transmit buffer
//   2 — NACK received on address byte
//   3 — NACK received on data byte
//   4 — other error
//   5 — timeout
pw::Status WireStatusToStatus(uint8_t wire_result) {
    switch (wire_result) {
        case 0: return pw::OkStatus();
        case 1: return pw::Status::ResourceExhausted();  // buffer full
        case 2: return pw::Status::NotFound();           // NACK on address
        case 3: return pw::Status::DataLoss();           // NACK on data
        case 5: return pw::Status::DeadlineExceeded();   // timeout
        default: return pw::Status::Unknown();
    }
}

// Completes a plain or repeated-start read into buf.
pw::Status Receive(uint8_t address, uint8_t* buf, size_t len) {
    size_t received = Wire.requestFrom(address, static_cast<size_t>(len),
                                       /*sendStop=*/true);
    if (received != len) {
        return pw::Status::Unavailable();
    }
    for (size_t i = 0; i < len; i++) {
        int b = Wire.read();
        if (b < 0) {
            return pw::Status::DataLoss();
        }
        buf[i] = static_cast<uint8_t>(b);
    }
    return pw::OkStatus();
}

}  // namespace

pw::Status ArduinoI2CBus::Init(uint8_t sda_pin, uint8_t scl_pin) {
    sda_pin_ = sda_pin;
    scl_pin_ = scl_pin;
    Wire.begin(static_cast<int>(sda_pin), static_cast<int>(scl_pin));
    return pw::OkStatus();
}

ArduinoI2CBus::ArduinoI2CBus()
    : recovery_(*this, []() -> uint32_t { return millis(); }) {}

void ArduinoI2CBus::StopDriver() {
    Wire.end();
    for (uint8_t pin : {sda_pin_, scl_pin_}) {
        // Level first, so enabling the output cannot pulse the line low.
        gpio_set_level(static_cast<gpio_num_t>(pin), 1);
        pinMode(pin, OUTPUT_OPEN_DRAIN | PULLUP);
    }
}

void ArduinoI2CBus::StartDriver() {
    Wire.begin(static_cast<int>(sda_pin_), static_cast<int>(scl_pin_));
}

// gpio_get_level() reads the pin whether Wire or StopDriver() configured it.
bool ArduinoI2CBus::SdaHigh() {
    return gpio_get_level(static_cast<gpio_num_t>(sda_pin_)) != 0;
}

bool ArduinoI2CBus::SclHigh() {
    return gpio_get_level(static_cast<gpio_num_t>(scl_pin_)) != 0;
}

void ArduinoI2CBus::SetSda(bool release) {
    gpio_set_level(static_cast<gpio_num_t>(sda_pin_), release ? 1 : 0);
}

void ArduinoI2CBus::SetScl(bool release) {
    gpio_set_level(static_cast<gpio_num_t>(scl_pin_), release ? 1 : 0);
}

// Half a period at 100 kHz.
void ArduinoI2CBus::DelayHalfBit() { delayMicroseconds(5); }

template <typename Attempt>
pw::Status ArduinoI2CBus::Transact(Attempt attempt) {
    pw::Status s = attempt();
    if (!s.ok()) {
        recovery_.OnFailure();
        s = attempt();
    }
    if (s.ok()) recovery_.OnSuccess();
    return s;
}

pw::Status ArduinoI2CBus::Write(uint8_t address,
                                const uint8_t* data,
                                size_t len) {
    auto attempt = [&]() -> pw::Status {
        Wire.beginTransmission(address);
        Wire.write(data, len);
        return WireStatusToStatus(Wire.endTransmission(/*sendStop=*/true));
    };
    return Transact(attempt);
}

pw::Status ArduinoI2CBus::Read(uint8_t address, uint8_t* buf, size_t len) {
    return Transact([&]() { return Receive(address, buf, len); });
}

pw::Status ArduinoI2CBus::ReadRegister(uint8_t address,
                                       uint8_t reg,
                                       uint8_t* buf,
                                       size_t len) {
    // A retry repeats the register write, not just the read.
    return Transact([&]() -> pw::Status {
        // sendStop=false holds the bus for a repeated start, which most I2C
        // sensors require between the register address and the data.
        Wire.beginTransmission(address);
        Wire.write(reg);
        pw::Status s =
            WireStatusToStatus(Wire.endTransmission(/*sendStop=*/false));
        if (!s.ok()) return s;
        return Receive(address, buf, len);
    });
}

pw::Status ArduinoI2CBus::WriteRegister(uint8_t address,
                                        uint8_t reg,
                                        const uint8_t* data,
                                        size_t len) {
    auto attempt = [&]() -> pw::Status {
        Wire.beginTransmission(address);
        Wire.write(reg);
        Wire.write(data, len);
        return WireStatusToStatus(Wire.endTransmission(/*sendStop=*/true));
    };
    return Transact(attempt);
}

}  // namespace firmware
