package app

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/serial"
)

// portRow is one detected serial port. `port` is the device name accepted by
// --port; the USB metadata is informational and may be empty on platforms
// without an enumerator (macOS).
type portRow struct {
	Name         string `json:"port"`
	USB          bool   `json:"usb"`
	VID          string `json:"vid,omitempty"`
	PID          string `json:"pid,omitempty"`
	SerialNumber string `json:"serial_number,omitempty"`
	Product      string `json:"product,omitempty"`
}

func portRows(infos []serial.Info) []portRow {
	rows := make([]portRow, 0, len(infos))
	for _, in := range infos {
		rows = append(rows, portRow{
			Name:         in.Name,
			USB:          in.IsUSB,
			VID:          in.VID,
			PID:          in.PID,
			SerialNumber: in.SerialNumber,
			Product:      in.Product,
		})
	}
	return rows
}

// RunPorts implements `ttypal ports`: list the serial ports the OS reports, so
// GUI shells do not have to duplicate platform enumeration.
func RunPorts(args []string, stdout, stderr io.Writer) int {
	return runPorts(args, stdout, stderr, serial.List)
}

func runPorts(args []string, stdout, stderr io.Writer, list func() ([]serial.Info, error)) int {
	fs := flag.NewFlagSet("ttypal ports", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print the port list as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	infos, err := list()
	if err != nil {
		fmt.Fprintf(stderr, "ttypal ports: %v\n", err)
		return 1
	}
	rows := portRows(infos)
	if !*asJSON {
		for _, row := range rows {
			fmt.Fprintln(stdout, row.Name)
		}
		return 0
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(rows); err != nil {
		fmt.Fprintf(stderr, "ttypal ports: %v\n", err)
		return 1
	}
	return 0
}
