// mo-server is the program you start. It is the "front desk" of MiniOrch:
// it listens for HTTP requests and passes them on to the store.
package main

import (
	"log"
	"net/http"

	"github.com/SardaKartik/miniorch/internal/server"
	"github.com/SardaKartik/miniorch/internal/store"
)

// addr is the address the server listens on. ":8000" means "port 8000 on this
// computer". Keeping it in one place means the log message below can never
// disagree with the port we really use.
const addr = ":8000"

// main is where the program starts (like `if __name__ == "__main__":` in Python).
// It wires the pieces together: store -> server -> network.
func main() {
	// 1. Build the notice board. It starts empty and lives in memory, so all
	//    jobs are lost when the program stops.
	s := store.NewMemoryStore()

	// 2. Build the front desk (the router) and give it the notice board.
	//    The result is an http.Handler: "something that can answer requests".
	handler := server.New(s)

	log.Println("mo-server listening on", addr)

	// 3. Open for business. ListenAndServe blocks forever, handing every
	//    incoming request to handler. If it ever stops (for example the port is
	//    already in use), log.Fatal prints the reason and exits.
	log.Fatal(http.ListenAndServe(addr, handler))
}
