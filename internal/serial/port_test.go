package serial

import (
	"errors"
	"testing"
)

func TestSelectExplicitPortBypassesEnumeration(t *testing.T) {
	got, err := Select(nil, Config{Port: "COM7"})
	if err != nil || got != "COM7" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestSelectAutoSingleUSB(t *testing.T) {
	infos := []Info{
		{Name: "COM1", IsUSB: false},
		{Name: "COM7", IsUSB: true, VID: "10C4", PID: "EA60", SerialNumber: "A1"},
	}
	got, err := Select(infos, Config{Port: "auto"})
	if err != nil || got != "COM7" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestSelectAutoFilters(t *testing.T) {
	infos := []Info{
		{Name: "COM3", IsUSB: true, VID: "0403", PID: "6001", SerialNumber: "FT1"},
		{Name: "COM7", IsUSB: true, VID: "10C4", PID: "EA60", SerialNumber: "CP1"},
	}
	cases := []struct {
		name string
		cfg  Config
		want string
	}{
		{"vid", Config{Port: "auto", VID: "10c4"}, "COM7"},
		{"pid", Config{Port: "auto", PID: "6001"}, "COM3"},
		{"serial", Config{Port: "auto", SerialNumber: "CP1"}, "COM7"},
		{"all", Config{Port: "auto", VID: "0403", PID: "6001", SerialNumber: "FT1"}, "COM3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Select(infos, tc.cfg)
			if err != nil || got != tc.want {
				t.Fatalf("got %q, %v want %q", got, err, tc.want)
			}
		})
	}
}

func TestSelectAutoNoMatch(t *testing.T) {
	infos := []Info{{Name: "COM1"}}
	if _, err := Select(infos, Config{Port: "auto"}); !errors.Is(err, ErrNoPort) {
		t.Fatalf("want ErrNoPort, got %v", err)
	}
}

func TestSelectAutoAmbiguous(t *testing.T) {
	infos := []Info{
		{Name: "COM3", IsUSB: true},
		{Name: "COM7", IsUSB: true},
	}
	if _, err := Select(infos, Config{Port: "auto"}); !errors.Is(err, ErrMultiplePorts) {
		t.Fatalf("want ErrMultiplePorts, got %v", err)
	}
}

func TestParityAndStopBitsMapping(t *testing.T) {
	// The mapping helpers are small but a regression here silently corrupts
	// framing on the wire, so pin the defaults.
	if parity("") != 0 || parity("none") != 0 {
		t.Fatal("default parity must be NoParity")
	}
	if stopBits(0) != 0 || stopBits(2) != 2 {
		t.Fatal("unexpected stop bit mapping")
	}
}

func TestValidateFramingRejectsSilentCoercion(t *testing.T) {
	if err := ValidateFraming(Config{Parity: "evn", StopBits: 1}); err == nil {
		t.Fatal("typo parity must be rejected, not coerced to no parity")
	}
	if err := ValidateFraming(Config{Parity: "none", StopBits: 3}); err == nil {
		t.Fatal("stop_bits 3 must be rejected, not coerced to 1")
	}
	if err := ValidateFraming(Config{Parity: "", StopBits: 0}); err != nil {
		t.Fatalf("defaults must stay valid: %v", err)
	}
	if err := ValidateFraming(Config{Parity: "Even", StopBits: 2}); err != nil {
		t.Fatalf("valid framing rejected: %v", err)
	}
}
