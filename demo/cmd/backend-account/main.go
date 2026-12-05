package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"code-contract/demo/pkg/crosframe"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:9002", "TCP listen address for Account Service")
	csgAddr := flag.String("csg", "127.0.0.1:31806", "CSG dlink control-plane address (empty to disable CSG registration)")
	instance := flag.String("instance", "AccountService", "Runtime instance suffix (defaults to AccountService, producing AccountService-AccountService; e.g. LocalAccountService)")
	serviceName := flag.String("service-name", "", "Published CROS RPC service name override (defaults to AccountService-<instance>)")
	flag.Parse()

	svcName := strings.TrimSpace(*serviceName)
	if svcName == "" {
		inst := strings.TrimSpace(*instance)
		if inst == "" {
			inst = "AccountService"
		}
		svcName = fmt.Sprintf("AccountService-%s", inst)
	}

	log.Printf("[backend-account] Initializing CROS RPC Account Service (service=%s)...", svcName)
	store := NewAccountStore()
	server := crosframe.NewServer(*addr, "backend-account")
	server.SetCSGAddr(*csgAddr)
	store.RegisterHandlersForService(server, svcName)

	if err := server.Start(); err != nil {
		log.Fatalf("[backend-account] Start failed: %v", err)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh

	log.Printf("[backend-account] Shutting down...")
	_ = server.Stop()
	log.Printf("[backend-account] Stopped gracefully.")
}
