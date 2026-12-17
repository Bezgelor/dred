// Command oidcstub runs a throwaway OpenID Connect provider for trying DRED's
// sign-in locally. Never expose it: anyone can sign in as anyone.
//
//	oidcstub -addr 127.0.0.1:9000 -client-id dred -client-secret dev-secret
//
// For scripted tests it also plays the authenticator app: oidcstub -totp KEY
// prints the current 2-step code for KEY (with -at, for a time in Unix
// seconds) and exits.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"time"

	"dred/internal/oidcstub"
	"dred/internal/totp"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:9000", "listen address")
	issuer := flag.String("issuer", "", "issuer URL (default http://ADDR)")
	clientID := flag.String("client-id", "dred", "the client id DRED is configured with")
	secret := flag.String("client-secret", "dev-secret", "the client secret DRED is configured with")
	totpKey := flag.String("totp", "", "print the current 2-step code for this key and exit")
	at := flag.Int64("at", 0, "with -totp: the time, in Unix seconds (default now)")
	flag.Parse()
	if *totpKey != "" {
		t := time.Now()
		if *at != 0 {
			t = time.Unix(*at, 0)
		}
		code, err := totp.Code(*totpKey, t)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(code)
		return
	}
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
