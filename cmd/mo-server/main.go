// mo-server is the program you start. It is the "front desk" of MiniOrch:
// it listens for HTTP requests and, later, passes them on to the store.
package main

import (
	"log"
	"net/http"
)

// addr is the address the server listens on. ":8000" means "port 8000 on this
// computer". Keeping it in one place means the log message below can never
// disagree with the port we really use.
const addr = ":8000"

func main() {
	// A "mux" is a router: it decides which function handles which URL.
	mux := http.NewServeMux()

	// When someone sends GET /healthz, run this function.
	// w is where we write our reply, r is the request we received.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("hello from MiniOrch"))
	})

	log.Println("mo-server listening on", addr)

	// Start listening. This blocks forever, serving requests. If it ever stops
	// (for example the port is already in use), log.Fatal prints why and exits.
	log.Fatal(http.ListenAndServe(addr, mux))
}
