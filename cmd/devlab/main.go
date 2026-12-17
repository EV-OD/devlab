// devlab serves the lab website: tickets to read and browser consoles to work in.
package main

import (
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"time"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/term"

	"github.com/EV-OD/devlab"
	"github.com/EV-OD/devlab/internal/server"
)

var version = "dev" // set at build time: -ldflags "-X main.version=<sha>"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version":
			fmt.Println("devlab", version) // the deploy script checks for this
			return
		case "hash-password":
			hashPassword()
			return
		default:
			fmt.Fprintln(os.Stderr, "usage: devlab [version | hash-password]")
			os.Exit(2)
		}
	}

	cfg, err := server.LoadConfig()
	if err != nil {
		log.Fatal(err)
	}
	tasks, err := fs.Sub(devlab.Tasks, "tasks")
	if err != nil {
		log.Fatal(err)
	}
	srv, err := server.New(cfg, tasks, devlab.Web)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("devlab %s listening on %s", version, cfg.Addr)
	hs := &http.Server{
		Addr: cfg.Addr, Handler: srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
	}
	log.Fatal(hs.ListenAndServe())
}

// hashPassword reads a password from the terminal (never from arguments, which
// would land in shell history) and prints its bcrypt hash.
func hashPassword() {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		log.Fatal("run this in a terminal: the password is typed, not piped")
	}
	fmt.Fprint(os.Stderr, "Admin password: ")
	a, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Fprint(os.Stderr, "Again: ")
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		log.Fatal(err)
	}
	if string(a) != string(b) || len(a) < 12 {
		log.Fatal("passwords differ, or shorter than 12 characters")
	}
	h, err := bcrypt.GenerateFromPassword(a, 12)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(string(h))
}
