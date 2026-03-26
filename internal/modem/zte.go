package modem

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
	"unicode/utf16"
)

// ZTE implements Gateway for the ZTE MF937 (and compatible) via its HTTP goform API.
type ZTE struct {
	client       *http.Client
	host         string
	password     string
	pollInterval time.Duration
	incoming     chan SMS
	ctx          context.Context
	cancel       context.CancelFunc
	waInner      string // wa_inner_version, cached at init for AD calculation
	crVer        string // cr_version, cached at init for AD calculation
}

func NewZTE(host, password string, pollInterval time.Duration) (*ZTE, error) {
	jar, _ := cookiejar.New(nil)
	ctx, cancel := context.WithCancel(context.Background())
	z := &ZTE{
		client: &http.Client{
			Jar:     jar,
			Timeout: 15 * time.Second,
		},
		host:         host,
		password:     password,
		pollInterval: pollInterval,
		incoming:     make(chan SMS, 16),
		ctx:          ctx,
		cancel:       cancel,
	}

	if err := z.probe(); err != nil {
		log.Printf("zte probe warning: %v", err)
	}

	if err := z.login(); err != nil {
		cancel()
		return nil, fmt.Errorf("zte login: %w", err)
	}

	z.checkStatus()
	z.waInner = z.getCmd("wa_inner_version")
	z.crVer = z.getCmd("cr_version")
	log.Printf("ZTE: cached wa_inner=%q cr_version=%q", z.waInner, z.crVer)
	go z.poll()
	return z, nil
}

func (z *ZTE) checkStatus() {
	cmds := []string{"modem_main_state", "pin_status", "network_type", "signalbar", "sim_number"}
	status := make(map[string]string)
	for _, cmd := range cmds {
		val := z.getCmd(cmd)
		status[cmd] = val
	}
	log.Printf("ZTE Status: State=%s, PIN=%s, Net=%s, Signal=%s, SIM=%s",
		status["modem_main_state"], status["pin_status"], status["network_type"], status["signalbar"], status["sim_number"])
}

func (z *ZTE) probe() error {
	req, _ := http.NewRequestWithContext(z.ctx, http.MethodGet, fmt.Sprintf("http://%s/index.html", z.host), nil)
	z.setHeaders(req)
	resp, err := z.client.Do(req)
	if err == nil {
		resp.Body.Close()
	}
	return err
}

func (z *ZTE) setHeaders(req *http.Request) {
	req.Header.Set("Origin", fmt.Sprintf("http://%s", z.host))
	req.Header.Set("Referer", fmt.Sprintf("http://%s/index.html", z.host))
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
}

func (z *ZTE) Incoming() <-chan SMS { return z.incoming }

func (z *ZTE) Close() error {
	z.cancel()
	return nil
}

func (z *ZTE) Send(number, text string) error {
	for _, chunk := range splitSMS(text) {
		if err := z.sendChunk(number, chunk); err != nil {
			return err
		}
	}
	return nil
}

func (z *ZTE) sendChunk(number, text string) error {
	ad, err := z.getAD()
	if err != nil {
		log.Printf("ZTE: getAD failed: %v", err)
	}

	msgBody, encodeType := smsEncode(text)

	now := time.Now()
	_, tzOffset := now.Zone()
	smsTime := fmt.Sprintf("%s;%+d", now.Format("06;01;02;15;04;05"), tzOffset/3600)

	// Build body with exact parameter order from the browser (AD always last).
	// url.Values.Encode() sorts alphabetically; some ZTE firmware parsers are order-sensitive.
	parts := []string{
		"isTest=false",
		"goformId=SEND_SMS",
		"notCallback=true",
		"Number=" + url.QueryEscape(number),
		"sms_time=" + url.QueryEscape(smsTime),
		"MessageBody=" + msgBody,
		"ID=-1",
		"encode_type=" + encodeType,
	}
	if ad != "" {
		parts = append(parts, "AD="+ad)
	}

	rawBody := strings.Join(parts, "&")
	resp, err := z.postRaw(rawBody)
	if err != nil {
		return err
	}

	result := resp["result"]
	if result != "1" && result != "success" && result != "0" {
		if result == "3" {
			z.login()
			return z.sendChunk(number, text)
		}
		return fmt.Errorf("SEND_SMS result=%s", result)
	}
	log.Printf("ZTE: SMS sent to %s", number)
	return nil
}

// smsEncode returns (MessageBody, encode_type) for the ZTE SEND_SMS API.
// MessageBody is always hex UCS2. encode_type tells the modem which
// on-air encoding to use: GSM7_default (160 chars/SMS) for ASCII-safe
// text, UNICODE (70 chars/SMS) when non-GSM7 characters are present.
func smsEncode(text string) (body, encodeType string) {
	for _, r := range text {
		if r > 0x7E || (r < 0x20 && r != '\n' && r != '\r') {
			return toUCS2Hex(text), "UNICODE"
		}
	}
	return toUCS2Hex(text), "GSM7_default"
}

// toUCS2Hex converts a string to UCS2 Big Endian hex string.
func toUCS2Hex(s string) string {
	var res strings.Builder
	for _, r := range utf16.Encode([]rune(s)) {
		fmt.Fprintf(&res, "%04X", r)
	}
	return res.String()
}

func (z *ZTE) getAD() (string, error) {
	// wa_inner_version and cr_version are cached at startup.
	// Only RD is fetched fresh — same pattern as the browser, which caches
	// the version strings at page load and fetches only RD before each send.
	if z.waInner == "" {
		return "", fmt.Errorf("wa_inner_version not cached (login may have failed)")
	}
	rd := z.getCmd("RD")
	if rd == "" {
		return "", fmt.Errorf("failed to get RD from modem")
	}
	// AD = MD5(MD5(wa_inner_version + cr_version) + RD), lowercase hex
	h1 := md5.Sum([]byte(z.waInner + z.crVer))
	h2 := md5.Sum([]byte(hex.EncodeToString(h1[:]) + rd))
	return hex.EncodeToString(h2[:]), nil
}

func (z *ZTE) getCmd(cmd string) string {
	raw, err := z.get(url.Values{"isTest": {"false"}, "cmd": {cmd}})
	if err != nil {
		return ""
	}
	field, ok := raw[cmd]
	if !ok {
		return ""
	}
	var s string
	if json.Unmarshal(field, &s) == nil {
		return s
	}
	// Some firmware versions return numeric fields (e.g. cr_version: 4)
	var n json.Number
	if json.Unmarshal(field, &n) == nil {
		return n.String()
	}
	return ""
}

func (z *ZTE) poll() {
	ticker := time.NewTicker(z.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-z.ctx.Done():
			close(z.incoming)
			return
		case <-ticker.C:
			z.processSMS()
		}
	}
}

func (z *ZTE) processSMS() {
	msgs, err := z.fetchSMS()
	if err != nil {
		log.Printf("ZTE: fetchSMS error: %v", err)
		return
	}
	if len(msgs) > 0 {
		log.Printf("ZTE: poll — %d message(s): %v", len(msgs), func() []string {
			s := make([]string, len(msgs))
			for i, m := range msgs {
				s[i] = fmt.Sprintf("id=%s from=%s tag=%s", m.ID, m.Number, m.Tag)
			}
			return s
		}())
	}
	for _, msg := range msgs {
		// tag 0=unread received, 1=read received; skip sent (2,3) and others
		if msg.Tag != "0" && msg.Tag != "1" {
			z.deleteSMS(msg.ID)
			continue
		}
		decoded := fromUCS2Hex(msg.Content)
		z.incoming <- SMS{From: msg.Number, Body: decoded}
		z.deleteSMS(msg.ID)
	}
}

type zteMessage struct {
	ID      string `json:"id"`
	Number  string `json:"number"`
	Content string `json:"content"`
	Tag     string `json:"tag"`
	Date    string `json:"date"`
}

func (z *ZTE) fetchSMS() ([]zteMessage, error) {
	// sms_data_total is the correct command per ZTE firmware service.js (le/getSMSMessages).
	// tags=10 = inbox (received), mem_store=1 = NV device memory,
	// data_per_page=500 per firmware config (SMS_DATABASE_SORT_SUPPORT:true).
	params := url.Values{
		"isTest": {"false"}, "cmd": {"sms_data_total"},
		"page": {"0"}, "data_per_page": {"20"},
		"mem_store": {"1"}, "tags": {"10"}, "order_by": {"order by id desc"},
	}
	raw, err := z.get(params)
	if err != nil {
		return nil, err
	}
	log.Printf("ZTE: fetchSMS response keys=%v raw=%s", func() []string {
		keys := make([]string, 0, len(raw))
		for k := range raw {
			keys = append(keys, k)
		}
		return keys
	}(), func() string {
		b, _ := json.Marshal(raw)
		if len(b) > 300 {
			return string(b[:300]) + "..."
		}
		return string(b)
	}())
	if result, ok := raw["result"]; ok {
		var r string
		if json.Unmarshal(result, &r) == nil && r == "3" {
			return nil, fmt.Errorf("session locked")
		}
	}
	msgRaw, ok := raw["messages"]
	if !ok {
		return nil, nil
	}
	var msgs []zteMessage
	if err := json.Unmarshal(msgRaw, &msgs); err == nil {
		return msgs, nil
	}
	var encoded string
	json.Unmarshal(msgRaw, &encoded)
	json.Unmarshal([]byte(encoded), &msgs)
	return msgs, nil
}

// fromUCS2Hex decodes a hex-encoded UCS-2 BE string (as stored by ZTE modem)
// into a UTF-8 Go string. Non-hex or malformed input is returned as-is.
func fromUCS2Hex(s string) string {
	if len(s)%4 != 0 || s == "" {
		return s // not valid UCS2 hex — return raw
	}
	u16 := make([]uint16, 0, len(s)/4)
	for i := 0; i < len(s); i += 4 {
		var v uint16
		for _, c := range s[i : i+4] {
			v <<= 4
			switch {
			case c >= '0' && c <= '9':
				v |= uint16(c - '0')
			case c >= 'a' && c <= 'f':
				v |= uint16(c-'a') + 10
			case c >= 'A' && c <= 'F':
				v |= uint16(c-'A') + 10
			default:
				return s // malformed hex
			}
		}
		u16 = append(u16, v)
	}
	return string(utf16.Decode(u16))
}

func (z *ZTE) deleteSMS(id string) {
	ad, _ := z.getAD()
	parts := []string{
		"isTest=false",
		"goformId=DELETE_SMS",
		"msg_id=" + url.QueryEscape(id+";"),
		"notCallback=true",
	}
	if ad != "" {
		parts = append(parts, "AD="+ad)
	}
	resp, err := z.postRaw(strings.Join(parts, "&"))
	if err != nil {
		log.Printf("ZTE: deleteSMS(%s) error: %v", id, err)
	} else if resp["result"] != "success" && resp["result"] != "0" && resp["result"] != "1" {
		log.Printf("ZTE: deleteSMS(%s) result=%s", id, resp["result"])
	}
}

// sha256Upper returns the SHA256 hex digest of s in UPPERCASE — matching the
// ZTE web UI's JavaScript SHA256 implementation (var p=1 → uppercase output).
func sha256Upper(s string) string {
	h := sha256.Sum256([]byte(s))
	return strings.ToUpper(hex.EncodeToString(h[:]))
}

func (z *ZTE) login() error {
	// ZTE firmware (WEB_ATTR_IF_SUPPORT_SHA256: 2) hashes the password as:
	//   SHA256(SHA256(rawPassword) + LD)
	// where LD is a nonce fetched from the modem and SHA256 outputs UPPERCASE hex.
	// LD is only non-empty after probe() seeds the HTTP session via GET /index.html.
	ld := z.getCmd("LD")
	h1 := sha256Upper(z.password)
	h2 := sha256Upper(h1 + ld)
	log.Printf("ZTE: login with LD=%q", ld)

	resp, err := z.post(url.Values{
		"goformId": {"LOGIN"},
		"password": {h2},
		"isTest":   {"false"},
	})
	if err != nil {
		return err
	}
	log.Printf("ZTE: Login result: %s", resp["result"])
	return nil
}

func (z *ZTE) get(params url.Values) (map[string]json.RawMessage, error) {
	reqURL := fmt.Sprintf("http://%s/goform/goform_get_cmd_process?%s", z.host, params.Encode())
	req, _ := http.NewRequestWithContext(z.ctx, http.MethodGet, reqURL, nil)
	z.setHeaders(req)
	res, err := z.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var result map[string]json.RawMessage
	return result, json.NewDecoder(res.Body).Decode(&result)
}

func (z *ZTE) post(params url.Values) (map[string]string, error) {
	return z.postRaw(params.Encode())
}

// postRaw posts a pre-encoded body. Used by sendChunk to preserve parameter
// order and set charset=UTF-8, matching the browser's Content-Type exactly.
func (z *ZTE) postRaw(body string) (map[string]string, error) {
	reqURL := fmt.Sprintf("http://%s/goform/goform_set_cmd_process", z.host)
	req, _ := http.NewRequestWithContext(z.ctx, http.MethodPost, reqURL, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	z.setHeaders(req)
	res, err := z.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var result map[string]string
	json.Unmarshal(raw, &result)
	return result, nil
}

func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\n' { return -1 }
		return r
	}, s)
}
