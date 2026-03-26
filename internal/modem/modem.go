package modem

import (
	"bufio"
	"bytes"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"go.bug.st/serial"
)

type SMS struct {
	From string
	Body string
}

type Modem struct {
	port     serial.Port
	scanner  *bufio.Scanner
	mu       sync.Mutex
	respCh   chan string
	incoming chan SMS
}

func New(portName string, baudRate int) (*Modem, error) {
	port, err := serial.Open(portName, &serial.Mode{BaudRate: baudRate})
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", portName, err)
	}

	m := &Modem{
		port:     port,
		respCh:   make(chan string, 16),
		incoming: make(chan SMS, 16),
	}
	m.scanner = bufio.NewScanner(port)
	m.scanner.Split(splitATResponse)

	go m.readLoop()

	if err := m.init(); err != nil {
		port.Close()
		return nil, err
	}
	return m, nil
}

// splitATResponse handles both newline-delimited responses and the "> " SMS prompt.
func splitATResponse(data []byte, atEOF bool) (advance int, token []byte, err error) {
	// Detect the SMS input prompt "> " before trying line splitting.
	if len(data) >= 2 && data[0] == '>' && data[1] == ' ' {
		return 2, []byte(">"), nil
	}
	return bufio.ScanLines(bytes.TrimLeft(data, "\r"), atEOF)
}

func (m *Modem) readLoop() {
	var pendingSender string
	for m.scanner.Scan() {
		line := strings.TrimSpace(m.scanner.Text())
		if line == "" {
			continue
		}

		// Incoming SMS notification: +CMT: "+521234567890","","26/03/20,10:00:00+00"
		if strings.HasPrefix(line, "+CMT:") {
			parts := strings.Split(line, `"`)
			if len(parts) >= 2 {
				pendingSender = parts[1]
			}
			continue
		}

		if pendingSender != "" {
			m.incoming <- SMS{From: pendingSender, Body: line}
			pendingSender = ""
			continue
		}

		// Command response — non-blocking send to avoid deadlock during URCs.
		select {
		case m.respCh <- line:
		default:
		}
	}
	if err := m.scanner.Err(); err != nil {
		log.Printf("modem read error: %v", err)
	}
	close(m.incoming)
}

// cmd sends an AT command and waits for OK or ERROR.
func (m *Modem) cmd(command string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := fmt.Fprintf(m.port, "%s\r\n", command); err != nil {
		return err
	}
	return m.waitOK(5 * time.Second)
}

func (m *Modem) waitOK(timeout time.Duration) error {
	deadline := time.After(timeout)
	for {
		select {
		case line := <-m.respCh:
			if line == "OK" {
				return nil
			}
			if strings.HasPrefix(line, "ERROR") ||
				strings.HasPrefix(line, "+CME ERROR") ||
				strings.HasPrefix(line, "+CMS ERROR") {
				return fmt.Errorf("modem: %s", line)
			}
			// echo or intermediate response, keep waiting
		case <-deadline:
			return fmt.Errorf("modem response timeout")
		}
	}
}

func (m *Modem) init() error {
	for _, c := range []string{
		"AT",                   // sanity check
		"AT+CMGF=1",            // text mode
		"AT+CNMI=2,2,0,0,0",   // deliver incoming SMS directly to serial port
	} {
		if err := m.cmd(c); err != nil {
			return fmt.Errorf("init %q: %w", c, err)
		}
	}
	return nil
}

// Send transmits an SMS to number with the given text.
// Long messages are split automatically.
func (m *Modem) Send(number, text string) error {
	for _, chunk := range splitSMS(text) {
		if err := m.sendChunk(number, chunk); err != nil {
			return err
		}
	}
	return nil
}

func (m *Modem) sendChunk(number, text string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := fmt.Fprintf(m.port, "AT+CMGS=\"%s\"\r\n", number); err != nil {
		return err
	}

	// Wait for the "> " prompt delivered by readLoop.
	deadline := time.After(5 * time.Second)
	for {
		select {
		case line := <-m.respCh:
			if line == ">" {
				goto sendBody
			}
		case <-deadline:
			return fmt.Errorf("SMS prompt timeout")
		}
	}

sendBody:
	if _, err := fmt.Fprintf(m.port, "%s\x1a", text); err != nil {
		return err
	}

	// Wait for +CMGS: <id> then OK.
	deadline = time.After(10 * time.Second)
	for {
		select {
		case line := <-m.respCh:
			if line == "OK" || strings.HasPrefix(line, "+CMGS:") {
				return nil
			}
			if strings.HasPrefix(line, "ERROR") || strings.HasPrefix(line, "+CMS ERROR") {
				return fmt.Errorf("send failed: %s", line)
			}
		case <-deadline:
			return fmt.Errorf("SMS send timeout")
		}
	}
}

// splitSMS splits text into 160-character chunks for single-segment SMS.
func splitSMS(text string) []string {
	const maxLen = 160
	runes := []rune(text)
	if len(runes) <= maxLen {
		return []string{text}
	}
	var parts []string
	for len(runes) > 0 {
		end := maxLen
		if end > len(runes) {
			end = len(runes)
		}
		parts = append(parts, string(runes[:end]))
		runes = runes[end:]
	}
	return parts
}

func (m *Modem) Close() error {
	return m.port.Close()
}
