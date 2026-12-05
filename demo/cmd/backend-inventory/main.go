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
	addr := flag.String("addr", "127.0.0.1:9003", "TCP listen address for Inventory Service")
	csgAddr := flag.String("csg", "127.0.0.1:31806", "CSG dlink control-plane address (empty to disable CSG registration)")
	instance := flag.String("instance", "InventoryService", "Runtime instance suffix (defaults to InventoryService, producing InventoryService-InventoryService)")
	serviceName := flag.String("service-name", "", "Published CROS RPC service name override (defaults to InventoryService-<instance>)")
	flag.Parse()

	svcName := strings.TrimSpace(*serviceName)
	if svcName == "" {
		inst := strings.TrimSpace(*instance)
		if inst == "" {
			inst = "InventoryService"
		}
		svcName = fmt.Sprintf("InventoryService-%s", inst)
	}

	log.Printf("[backend-inventory] Initializing CROS RPC Inventory Service (service=%s)...", svcName)
	store := NewInventoryStore()
	server := crosframe.NewServer(*addr, "backend-inventory")
	server.SetCSGAddr(*csgAddr)
	store.RegisterHandlersForService(server, svcName)

	if err := server.Start(); err != nil {
		log.Fatalf("[backend-inventory] Start failed: %v", err)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh

	log.Printf("[backend-inventory] Shutting down...")
	_ = server.Stop()
	log.Printf("[backend-inventory] Stopped gracefully.")
}
