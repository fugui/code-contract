package models

import (
	"testing"
	"time"

	"code-common/backend/testdb"
	"code-contract/config"
)

func TestRpcRecordTerminology_ConstantsAndSchema(t *testing.T) {
	if got := (RpcRecord{}).TableName(); got != "contract_rpc_records" {
		t.Fatalf("RpcRecord.TableName() = %q, want contract_rpc_records", got)
	}

	pm := &PartitionManager{}
	partName := pm.FormatPartitionName(time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC))
	if partName != "contract_rpc_records_y2026m11d29" {
		t.Fatalf("FormatPartitionName = %q, want contract_rpc_records_y2026m11d29", partName)
	}
	if !partitionNameRegex.MatchString(partName) {
		t.Fatalf("partitionNameRegex did not match %q", partName)
	}

	if ProcDepSourceRpc != "RPC_OBSERVED" {
		t.Fatalf("ProcDepSourceRpc = %q, want RPC_OBSERVED", ProcDepSourceRpc)
	}
	if RpcDirIngress != "INGRESS" || RpcDirEgress != "EGRESS" {
		t.Fatalf("RpcDir constants mismatch: INGRESS=%q EGRESS=%q", RpcDirIngress, RpcDirEgress)
	}

	t.Run("IsolatedDB_SchemaAndCheck", func(t *testing.T) {
		db := testdb.SetupIsolatedDB(t, config.ServiceName)
		if err := SetupWithDB(db); err != nil {
			t.Fatalf("SetupWithDB failed: %v", err)
		}

		for _, regName := range []string{"contract_rpc_records", "contract_rpc_records_id_seq"} {
			var resolved *string
			if err := db.Raw("SELECT to_regclass(?)", regName).Scan(&resolved).Error; err != nil {
				t.Fatalf("to_regclass(%s) failed: %v", regName, err)
			}
			if resolved == nil || *resolved == "" {
				t.Fatalf("expected %s to exist in isolated DB", regName)
			}
		}

		var idxCount int64
		if err := db.Raw(`
SELECT COUNT(*) FROM pg_indexes
WHERE tablename = 'contract_rpc_records' AND indexname = 'idx_contract_rr_session_req_ns'
`).Scan(&idxCount).Error; err != nil {
			t.Fatalf("query index failed: %v", err)
		}
		if idxCount != 1 {
			t.Fatalf("expected idx_contract_rr_session_req_ns on contract_rpc_records, got %d", idxCount)
		}

		var retention ModuleSetting
		if err := db.Where("setting_key = ?", "rpc_record_retention_days").First(&retention).Error; err != nil {
			t.Fatalf("query rpc_record_retention_days failed: %v", err)
		}
		if retention.SettingVal != "30" {
			t.Fatalf("rpc_record_retention_days = %q, want \"30\"", retention.SettingVal)
		}

		pgrp := ArchProcessGroup{Code: "PGRP_ADR33", Name: "ADR33进程组"}
		if err := db.Create(&pgrp).Error; err != nil {
			t.Fatalf("create ArchProcessGroup failed: %v", err)
		}
		ap := ArchProcess{GroupID: Uint64Ptr(pgrp.ID), Code: "AP_ADR33", Name: "ADR33进程", DefaultListenPort: 9101}
		if err := db.Create(&ap).Error; err != nil {
			t.Fatalf("create ArchProcess failed: %v", err)
		}
		ag := Agent{Name: "agent-adr33", Endpoint: "http://127.0.0.1:9099", Scope: ScopeShared, Status: AgentStatusOnline}
		if err := db.Create(&ag).Error; err != nil {
			t.Fatalf("create Agent failed: %v", err)
		}
		proc := Process{
			AgentID:             ag.ID,
			ArchProcessID:       ap.ID,
			EffectiveListenPort: 9101,
			OverrideCmdPattern:  "proc-adr33",
		}
		if err := db.Create(&proc).Error; err != nil {
			t.Fatalf("create Process failed: %v", err)
		}

		dep := ProcessDependency{
			ConsumerProcessID:     proc.ID,
			AgentID:               ag.ID,
			ConsumerArchProcessID: ap.ID,
			ServiceName:           "demo.adr33.EchoService",
			ProviderKind:          ProviderKindOffline,
			Source:                ProcDepSourceRpc,
			Status:                PlacementStatusActive,
		}
		if err := db.Create(&dep).Error; err != nil {
			t.Fatalf("insert ProcessDependency with Source=%q failed: %v", ProcDepSourceRpc, err)
		}
	})
}
