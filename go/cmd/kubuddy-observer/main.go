// Command kubuddy-observer prepares and checks observer files offline. It
// neither contacts Kubernetes nor overwrites an existing policy or client.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	cfg "github.com/yi-nology/kubuddy-sdk/go/internal/observerconfig"
)

const usage = `Usage:
  kubuddy-observer issue  (-init | -policy FILE) -scope FILE -ttl 720h -out NEW_DIR
  kubuddy-observer verify -policy FILE -scope FILE -client FILE
  kubuddy-observer revoke -policy FILE -client FILE -out NEW_DIR

Use -init only for a new server. To rotate, issue with the existing policy,
install the updated policy first, then switch clients and revoke the old key.
Only policy.json belongs on the server. Never distribute the whole directory.`

var errUsage = errors.New(usage)

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--help" || os.Args[1] == "-h") {
		fmt.Println(usage)
		return
	}
	if err := run(os.Args[1:], os.Stdout, time.Now()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, w io.Writer, now time.Time) error {
	if len(args) == 0 {
		return errUsage
	}
	fs := flag.NewFlagSet("kubuddy-observer", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	initial := fs.Bool("init", false, "start a new policy")
	policy := fs.String("policy", "", "server policy")
	scopePath := fs.String("scope", "", "caller scope")
	clientPath := fs.String("client", "", "existing client file")
	out := fs.String("out", "", "new output directory")
	ttl := fs.Duration("ttl", 0, "credential lifetime")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		return errUsage
	}

	switch args[0] {
	case "issue":
		if *initial == (*policy != "") || *clientPath != "" || *out == "" || *scopePath == "" || *ttl < time.Second || *ttl%time.Second != 0 {
			return errUsage
		}
	case "verify":
		if *initial || *policy == "" || *scopePath == "" || *clientPath == "" || *out != "" || *ttl != 0 {
			return errUsage
		}
	case "revoke":
		if *initial || *policy == "" || *scopePath != "" || *clientPath == "" || *out == "" || *ttl != 0 {
			return errUsage
		}
	default:
		return errUsage
	}

	var grants []grant
	if !*initial {
		var err error
		grants, err = readPolicy(*policy)
		if err != nil {
			return err
		}
	}
	if args[0] == "issue" {
		if len(grants) >= maxGrants {
			return errors.New("32 grants already present, revoke one before issuing")
		}
		req, err := readRequest(*scopePath)
		if err != nil {
			return err
		}
		client, g := issue(req, now.Add(*ttl).Unix())
		if err = writeOutput(*out, append(grants, g), &client); err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "created policy.json (%d grants) and client.json (expires %s)\n", len(grants)+1, time.Unix(g.Expires, 0).UTC().Format(time.RFC3339))
		return err
	}
	client, err := cfg.ReadCredential(*clientPath)
	if err != nil {
		return err
	}
	i, err := find(grants, client)
	if err != nil {
		return err
	}
	if args[0] == "verify" {
		req, err := readRequest(*scopePath)
		if err != nil {
			return err
		}
		if err = verify(req, grants[i], client, now.Unix()); err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "policy and client match (expires %s)\n", time.Unix(grants[i].Expires, 0).UTC().Format(time.RFC3339))
		return err
	}
	if len(grants) == 1 {
		return errors.New("last grant: remove the server policy to disable observation, no files written")
	}
	remaining := slices.Delete(grants, i, i+1)
	if err = writeOutput(*out, remaining, nil); err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "created policy.json (%d grants remaining)\n", len(remaining))
	return err
}

func writeOutput(dir string, grants []grant, client *cfg.Credential) error {
	policy, err := json.Marshal(grants)
	if err != nil {
		return errPolicy
	}
	policy = append(policy, '\n')
	if _, err = parsePolicy(policy); err != nil {
		return err
	}
	var payload []byte
	if client != nil {
		payload, err = json.Marshal(client)
		if err != nil || len(payload)+1 > cfg.MaxCredentialBytes {
			return errScope
		}
		payload = append(payload, '\n')
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return errors.New("output directory must be new and writable")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return errors.New("cannot open output directory")
	}
	defer func() { _ = root.Close() }()
	if client != nil {
		if err := writePrivate(root, "client.json", payload); err != nil {
			return err
		}
	}
	if err := writePrivate(root, "policy.json", policy); err != nil {
		if client != nil {
			_ = root.Remove("client.json")
		}
		return err
	}
	return nil
}

func writePrivate(root *os.Root, name string, data []byte) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errors.New("cannot create private output file")
	}
	_, err = f.Write(data)
	if closeErr := f.Close(); err != nil || closeErr != nil {
		_ = root.Remove(name)
		return errors.New("cannot write private output file")
	}
	return nil
}
