package main

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/url"
	"strings"
	"testing"
)

func TestGeminiConnectionFailure(t *testing.T) {
	for _, tc := range []struct {
		err    error
		reason string
		retry  bool
	}{
		{context.DeadlineExceeded, "tempo limite excedido", true},
		{context.Canceled, "solicitação cancelada", false},
		{io.EOF, "conexão interrompida", true},
		{&net.DNSError{IsTemporary: true}, "falha de DNS", true},
		{&net.DNSError{IsNotFound: true}, "falha de DNS", false},
		{&tls.CertificateVerificationError{Err: errors.New("segredo")}, "certificado TLS inválido", false},
		{errors.New("segredo"), "erro de transporte", false},
	} {
		reason, retry := geminiConnectionFailure(&url.Error{Op: "Post", URL: "https://example.org/segredo", Err: tc.err})
		if reason != tc.reason || retry != tc.retry || strings.Contains(reason, "segredo") {
			t.Errorf("motivo %q, repetir %v", reason, retry)
		}
	}
}
