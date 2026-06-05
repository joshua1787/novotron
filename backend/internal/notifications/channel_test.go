package notifications

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/smtp"
	"strings"
	"testing"
)

func TestNtfyChannelSendsPostToTopic(t *testing.T) {
	var gotPath string
	var gotTitle string
	var gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("method = %s, want POST", r.Method)
		}
		gotPath = r.URL.Path
		gotTitle = r.Header.Get("Title")
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read request body: %v", err)
		}
		gotBody = string(body)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	channel := NtfyChannel{BaseURL: server.URL + "/base", Topic: "fallback-topic", HTTPClient: server.Client()}
	err := channel.Send(context.Background(), Message{
		Target:  "/owner-alerts/",
		Subject: "Critical counter alert",
		Body:    "Bill was edited after payment.",
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if gotPath != "/base/owner-alerts" {
		t.Fatalf("path = %q, want /base/owner-alerts", gotPath)
	}
	if gotTitle != "Critical counter alert" {
		t.Fatalf("Title = %q, want subject", gotTitle)
	}
	if gotBody != "Bill was edited after payment." {
		t.Fatalf("body = %q, want notification body", gotBody)
	}
}

func TestNtfyChannelReturnsServerError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "topic disabled", http.StatusBadGateway)
	}))
	defer server.Close()

	channel := NtfyChannel{BaseURL: server.URL, Topic: "alerts", HTTPClient: server.Client()}
	err := channel.Send(context.Background(), Message{Subject: "Alert", Body: "body"})
	if err == nil {
		t.Fatal("Send accepted failed ntfy response")
	}
	if !strings.Contains(err.Error(), "502") {
		t.Fatalf("error = %q, want status code", err)
	}
}

func TestWhatsAppChannelSendsProviderPayload(t *testing.T) {
	var gotAuthorization string
	var gotContentType string
	var gotPayload map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("method = %s, want POST", r.Method)
		}
		gotAuthorization = r.Header.Get("Authorization")
		gotContentType = r.Header.Get("Content-Type")
		if err := json.NewDecoder(r.Body).Decode(&gotPayload); err != nil {
			t.Fatalf("decode provider payload: %v", err)
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	channel := WhatsAppChannel{Endpoint: server.URL, Token: "provider-token", HTTPClient: server.Client()}
	err := channel.Send(context.Background(), Message{
		Target:  "+919999999999",
		Subject: "Critical Novotron alert",
		Body:    "Post-payment edit detected",
		Payload: map[string]any{"alert_id": "alert-123", "severity": "critical"},
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if gotAuthorization != "Bearer provider-token" {
		t.Fatalf("Authorization = %q, want bearer token", gotAuthorization)
	}
	if gotContentType != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", gotContentType)
	}
	if gotPayload["to"] != "+919999999999" {
		t.Fatalf("to = %#v, want opted-in target", gotPayload["to"])
	}
	if gotPayload["type"] != "text" {
		t.Fatalf("type = %#v, want text", gotPayload["type"])
	}
	if gotPayload["subject"] != "Critical Novotron alert" {
		t.Fatalf("subject = %#v, want alert subject", gotPayload["subject"])
	}
	text, ok := gotPayload["text"].(map[string]any)
	if !ok || text["body"] != "Post-payment edit detected" {
		t.Fatalf("text payload = %#v, want body", gotPayload["text"])
	}
	metadata, ok := gotPayload["metadata"].(map[string]any)
	if !ok || metadata["severity"] != "critical" {
		t.Fatalf("metadata = %#v, want alert metadata", gotPayload["metadata"])
	}
}

func TestWhatsAppChannelReturnsProviderError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "daily limit exceeded", http.StatusTooManyRequests)
	}))
	defer server.Close()

	channel := WhatsAppChannel{Endpoint: server.URL, Token: "provider-token", HTTPClient: server.Client()}
	err := channel.Send(context.Background(), Message{
		Target:  "+919999999999",
		Subject: "Critical Novotron alert",
		Body:    "body",
	})
	if err == nil {
		t.Fatal("Send accepted failed WhatsApp provider response")
	}
	if !strings.Contains(err.Error(), "429") {
		t.Fatalf("error = %q, want status code", err)
	}
}

func TestSMTPChannelSendsPlainTextEmail(t *testing.T) {
	var gotAddr string
	var gotAuth smtp.Auth
	var gotFrom string
	var gotTo []string
	var gotMsg string

	channel := SMTPChannel{
		Host: "localhost",
		Port: "1025",
		From: "alerts@novotron.local",
		SendMail: func(addr string, auth smtp.Auth, from string, to []string, msg []byte) error {
			gotAddr = addr
			gotAuth = auth
			gotFrom = from
			gotTo = append([]string(nil), to...)
			gotMsg = string(msg)
			return nil
		},
	}
	err := channel.Send(context.Background(), Message{
		Target:  "owner@example.com",
		Subject: "Daily\r\nDigest",
		Body:    "Net sales: 9360",
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if gotAddr != "localhost:1025" {
		t.Fatalf("addr = %q, want localhost:1025", gotAddr)
	}
	if gotAuth != nil {
		t.Fatalf("auth = %#v, want nil for MailHog", gotAuth)
	}
	if gotFrom != "alerts@novotron.local" {
		t.Fatalf("from = %q, want alerts sender", gotFrom)
	}
	if len(gotTo) != 1 || gotTo[0] != "owner@example.com" {
		t.Fatalf("to = %#v, want owner@example.com", gotTo)
	}
	for _, want := range []string{
		"From: alerts@novotron.local\r\n",
		"To: owner@example.com\r\n",
		"Subject: Daily  Digest\r\n",
		"Content-Type: text/plain; charset=UTF-8\r\n",
		"\r\nNet sales: 9360\r\n",
	} {
		if !strings.Contains(gotMsg, want) {
			t.Fatalf("message missing %q; full message:\n%s", want, gotMsg)
		}
	}
}
