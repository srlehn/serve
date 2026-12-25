package usblink

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"
)

// usbmuxd is the socket of usbmuxd on Linux and macOS.
const usbmuxd = `/var/run/usbmuxd`

// Each message is a property list in XML behind four little-endian numbers: the
// length with them, the version of the protocol, the kind of the message, and a
// tag that the answer repeats.
const (
	muxHeaderLen = 16
	muxVersion   = 1
	muxPlist     = 8
	maxMessage   = 1 << 20
)

// devices returns the numbers that usbmuxd gave the phones on a cable.
func devices(ctx context.Context, socket string) ([]int, error) {
	conn, answer, err := ask(ctx, socket, `<key>MessageType</key><string>ListDevices</string>`)
	if err != nil {
		return nil, err
	}
	conn.Close()
	var ids []int
	list, _ := answer[`DeviceList`].([]any)
	for _, entry := range list {
		device, _ := entry.(map[string]any)
		properties, _ := device[`Properties`].(map[string]any)
		// it also lists phones that it reaches over the Wi-Fi
		if id, ok := device[`DeviceID`].(int); ok && properties[`ConnectionType`] == `USB` {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// connect connects to a port of a phone.
func connect(ctx context.Context, socket string, id, port int) (net.Conn, error) {
	// the number has the bytes of the port in network order
	swapped := port>>8&0xff | port&0xff<<8
	conn, answer, err := ask(ctx, socket, fmt.Sprintf(
		`<key>MessageType</key><string>Connect</string><key>DeviceID</key><integer>%d</integer><key>PortNumber</key><integer>%d</integer>`, id, swapped))
	if err != nil {
		return nil, err
	}
	if result, ok := answer[`Number`].(int); !ok || result != 0 {
		conn.Close()
		return nil, fmt.Errorf(`usblink: usbmuxd refuses the connection: %v`, answer[`Number`])
	}
	return conn, nil
}

// ask sends usbmuxd a message, given by the entries of its dictionary, and
// returns the answer and the connection it came on.
func ask(ctx context.Context, socket, entries string) (net.Conn, map[string]any, error) {
	dialer := net.Dialer{Timeout: patience}
	conn, err := dialer.DialContext(ctx, `unix`, socket)
	if err != nil {
		return nil, nil, err
	}
	answer, err := exchange(conn, entries)
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	return conn, answer, nil
}

func exchange(conn net.Conn, entries string) (map[string]any, error) {
	conn.SetDeadline(time.Now().Add(patience))
	body := xml.Header + `<plist version="1.0"><dict>` + entries +
		`<key>ClientVersionString</key><string>serve</string><key>ProgName</key><string>serve</string></dict></plist>`
	message := make([]byte, 0, muxHeaderLen+len(body))
	for _, n := range []int{muxHeaderLen + len(body), muxVersion, muxPlist, 1} {
		message = binary.LittleEndian.AppendUint32(message, uint32(n))
	}
	if _, err := conn.Write(append(message, body...)); err != nil {
		return nil, err
	}
	header := make([]byte, muxHeaderLen)
	if _, err := io.ReadFull(conn, header); err != nil {
		return nil, err
	}
	size := binary.LittleEndian.Uint32(header)
	if size < muxHeaderLen || size > maxMessage {
		return nil, fmt.Errorf(`usblink: usbmuxd answers with %d bytes`, size)
	}
	data := make([]byte, size-muxHeaderLen)
	if _, err := io.ReadFull(conn, data); err != nil {
		return nil, err
	}
	answer, err := parsePlist(data)
	if err != nil {
		return nil, err
	}
	return answer, conn.SetDeadline(time.Time{})
}

// parsePlist returns the dictionary of a property list. Of its values it knows
// dictionaries, arrays, integers and strings; any other is nil.
func parsePlist(data []byte) (map[string]any, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	for {
		token, err := d.Token()
		if err != nil {
			return nil, err
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local != `plist` {
			value, err := plistValue(d, start, 0)
			if err != nil {
				return nil, err
			}
			dict, ok := value.(map[string]any)
			if !ok {
				return nil, errors.New(`usblink: the answer of usbmuxd is no dictionary`)
			}
			return dict, nil
		}
	}
}

func plistValue(d *xml.Decoder, start xml.StartElement, depth int) (any, error) {
	if depth > 10 {
		return nil, errors.New(`usblink: the answer of usbmuxd is nested too deep`)
	}
	switch start.Name.Local {
	case `string`, `key`:
		var text string
		err := d.DecodeElement(&text, &start)
		return text, err
	case `integer`:
		var text string
		if err := d.DecodeElement(&text, &start); err != nil {
			return nil, err
		}
		n, err := strconv.Atoi(text)
		if err != nil {
			return nil, nil // as large as no number that is read here
		}
		return n, nil
	case `dict`, `array`:
	default:
		return nil, d.Skip()
	}
	dict, list, key := map[string]any{}, []any(nil), ``
	for {
		token, err := d.Token()
		if err != nil {
			return nil, err
		}
		switch token := token.(type) {
		case xml.EndElement:
			if start.Name.Local == `dict` {
				return dict, nil
			}
			return list, nil
		case xml.StartElement:
			value, err := plistValue(d, token, depth+1)
			if err != nil {
				return nil, err
			}
			if token.Name.Local == `key` {
				key, _ = value.(string)
			} else {
				dict[key] = value
				list = append(list, value)
			}
		}
	}
}
