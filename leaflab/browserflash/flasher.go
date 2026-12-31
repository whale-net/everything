package browserflash

import "context"

// SerialFlasher is the browser-side serial port contract the flash flow
// uses. The JS adapter over esptool-js implements it in the wasm build;
// tests use FakeSerialFlasher.
type SerialFlasher interface {
	Chip(ctx context.Context) (string, error)
	FlashSize(ctx context.Context) (string, error)
	MAC(ctx context.Context) (string, error)
	Read(ctx context.Context, address, length uint32) ([]byte, error)
	Write(ctx context.Context, address uint32, data []byte) error
	EraseAll(ctx context.Context) error
	Verify(ctx context.Context) error
}

// FakeSerialFlasher is an in-memory SerialFlasher for native tests.
type FakeSerialFlasher struct {
	ChipValue      string
	FlashSizeValue string
	MACValue       string
	Memory         []byte
}

func (f *FakeSerialFlasher) Chip(context.Context) (string, error)      { return f.ChipValue, nil }
func (f *FakeSerialFlasher) FlashSize(context.Context) (string, error) { return f.FlashSizeValue, nil }
func (f *FakeSerialFlasher) MAC(context.Context) (string, error)       { return f.MACValue, nil }

func (f *FakeSerialFlasher) Read(_ context.Context, address, length uint32) ([]byte, error) {
	end := int(address) + int(length)
	if end > len(f.Memory) {
		end = len(f.Memory)
	}
	if int(address) >= end {
		return nil, nil
	}
	out := make([]byte, end-int(address))
	copy(out, f.Memory[address:end])
	return out, nil
}

func (f *FakeSerialFlasher) Write(_ context.Context, address uint32, data []byte) error {
	end := int(address) + len(data)
	if end > len(f.Memory) {
		grown := make([]byte, end)
		copy(grown, f.Memory)
		f.Memory = grown
	}
	copy(f.Memory[address:end], data)
	return nil
}

func (f *FakeSerialFlasher) EraseAll(context.Context) error {
	f.Memory = nil
	return nil
}

func (f *FakeSerialFlasher) Verify(context.Context) error { return nil }
