// Command oidcstub runs a throwaway OpenID Connect provider for trying DRED's
// sign-in locally. Never expose it: anyone can sign in as anyone.
//
//	oidcstub -addr 127.0.0.1:9000 -client-id dred -client-secret dev-secret
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"dred/internal/oidcstub"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:9000", "listen address")
	issuer := flag.String("issuer", "", "issuer URL (default http://ADDR)")
	clientID := flag.String("client-id", "dred", "the client id DRED is configured with")
	secret := flag.String("client-secret", "dev-secret", "the client secret DRED is configured with")
	flag.Parse()
	if *issuer == "" {
		*issuer = "http://" + *addr
	}
	p := &oidcstub.Provider{Issuer: *issuer, ClientID: *clientID, ClientSecret: *secret, Users: []oidcstub.User{
		{Subject: "1001", Name: "Kaihanga", Email: "kaihanga@example.org", EmailVerified: true},
		{Subject: "1002", Name: "Test Player", Email: "player@example.org", EmailVerified: true},
		{Subject: "1003", Name: "Unverified", Email: "unverified@example.org"},
	}}
	log.Printf("OIDC stub at %s (issuer %s, client %s); test use only", *addr, *issuer, *clientID)
	srv := &http.Server{Addr: *addr, Handler: p, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
