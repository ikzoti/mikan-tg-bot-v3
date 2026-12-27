// sign manages Ed25519 keys, computes the deterministic UI bundle SHA-256,
// and signs mikan.addon.json for Mikan Addon Protocol v3.
//
//	go run ./tools/sign -new
//	go run ./tools/sign -bundle
//	go run ./tools/sign -key-env MIKAN_ADDON_KEY -public
//	go run ./tools/sign -key-env MIKAN_ADDON_KEY mikan.addon.json > mikan.addon.json.sig
//	go run ./tools/sign -verify mikan.addon.json.sig mikan.addon.json
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"mikanbot/internal/addon"
)

const manifestSignContext = "mikan addon manifest v3\n"

func formatPublicKey(pub ed25519.PublicKey) (string, error) {
	spki, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", err
	}
	return "ed25519:" + base64.StdEncoding.EncodeToString(spki), nil
}

func parsePublicKey(s string) (ed25519.PublicKey, error) {
	b64, ok := strings.CutPrefix(strings.TrimSpace(s), "ed25519:")
	if !ok {
		return nil, fmt.Errorf("publisher.key must start with ed25519 prefix")
	}
	der, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, err
	}
	k, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, err
	}
	pub, ok := k.(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("publisher.key is not an Ed25519 SPKI public key")
	}
	return pub, nil
}

func main() {
	env := flag.String("key-env", "MIKAN_ADDON_KEY", "env var holding base64 ed25519 seed/key")
	public := flag.Bool("public", false, "print v3 publisher.key (ed25519:<base64 SPKI DER>)")
	fresh := flag.Bool("new", false, "generate new Ed25519 keypair")
	bundle := flag.Bool("bundle", false, "print deterministic sha256:<hex> of embedded UI bundle tar")
	verify := flag.String("verify", "", "verify signature file against manifest using publisher.key")
	flag.Parse()

	if *bundle {
		_, hash, err := addon.BuildUIBundle()
		if err != nil {
			fail(err)
		}
		fmt.Println(hash)
		return
	}

	if *fresh {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			fail(err)
		}
		pk, err := formatPublicKey(pub)
		if err != nil {
			fail(err)
		}
		fmt.Println("secret (MIKAN_ADDON_KEY):", base64.StdEncoding.EncodeToString(priv.Seed()))
		fmt.Println("publisher.key:", pk)
		return
	}

	if *verify != "" {
		if flag.NArg() != 1 {
			fail(fmt.Errorf("usage: sign -verify <sigfile> <manifest>"))
		}
		sigRaw, err := os.ReadFile(*verify)
		if err != nil {
			fail(err)
		}
		sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sigRaw)))
		if err != nil {
			fail(fmt.Errorf("decode signature: %w", err))
		}
		data, err := os.ReadFile(flag.Arg(0))
		if err != nil {
			fail(err)
		}
		var mf struct {
			Publisher struct {
				Key string `json:"key"`
			} `json:"publisher"`
		}
		if err := json.Unmarshal(data, &mf); err != nil {
			fail(err)
		}
		pub, err := parsePublicKey(mf.Publisher.Key)
		if err != nil {
			fail(err)
		}
		msg := append([]byte(manifestSignContext), data...)
		if !ed25519.Verify(pub, msg, sig) {
			fail(fmt.Errorf("signature verification failed"))
		}
		fmt.Println("ok")
		return
	}

	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(os.Getenv(*env)))
	if err != nil {
		fail(fmt.Errorf("%s: %w", *env, err))
	}
	var priv ed25519.PrivateKey
	switch len(raw) {
	case ed25519.SeedSize:
		priv = ed25519.NewKeyFromSeed(raw)
	case ed25519.PrivateKeySize:
		derived := ed25519.NewKeyFromSeed(raw[:ed25519.SeedSize])
		if !bytes.Equal(derived, raw) {
			fail(fmt.Errorf("%s: public key half does not match seed", *env))
		}
		priv = derived
	default:
		fail(fmt.Errorf("%s: %d bytes, want 32 or 64", *env, len(raw)))
	}
	if *public {
		pk, err := formatPublicKey(priv.Public().(ed25519.PublicKey))
		if err != nil {
			fail(err)
		}
		fmt.Println(pk)
		return
	}
	if flag.NArg() != 1 {
		fail(fmt.Errorf("usage: sign -key-env VAR <file>"))
	}
	data, err := os.ReadFile(flag.Arg(0))
	if err != nil {
		fail(err)
	}
	msg := append([]byte(manifestSignContext), data...)
	fmt.Println(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg)))
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "sign:", err)
	os.Exit(1)
}
