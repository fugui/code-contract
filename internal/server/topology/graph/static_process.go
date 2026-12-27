package graph

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"

	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// validateIPv4Endpoint 校验 IPv4:Port
func validateIPv4Endpoint(ep string) error {
	host, portStr, err := net.SplitHostPort(ep)
	if err != nil {
		return ErrInvalidExtraDownstream
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() == nil {
		return ErrInvalidExtraDownstream
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return ErrInvalidExtraDownstream
	}
	return nil
}

// CreateProcess 创建进程并挂载架构进程 (多环境 1:1 挂载模型)
func CreateProcess(db *gorm.DB, in ProcessInput) (*models.Process, error) {
	for _, ep := range in.ExtraDownstreams {
		if err := validateIPv4Endpoint(ep); err != nil {
			return nil, err
		}
	}

	var agent models.Agent
	if in.AgentID == 0 {
		if err := db.Where("scope = ?", "SHARED").First(&agent).Error; err != nil {
			if err := db.First(&agent).Error; err != nil {
				agent = models.Agent{
					Name:        "default-host-agent",
					Endpoint:    "127.0.0.1:8090",
					Scope:       models.ScopeShared,
					Status:      models.AgentStatusOnline,
					Description: "系统预置默认宿主 Agent",
				}
				if err := db.Create(&agent).Error; err != nil {
					return nil, err
				}
			}
		}
		in.AgentID = agent.ID
	} else {
		if err := db.First(&agent, in.AgentID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrAgentNotFound
			}
			return nil, err
		}
	}

	if agent.LeaseType != "" {
		return nil, ErrAgentHasActiveLease
	}

	if in.ListenPort < 0 || in.ListenPort > 65535 {
		return nil, ErrInvalidListenPort
	}
	if in.OverrideListenPort != nil && (*in.OverrideListenPort < 0 || *in.OverrideListenPort > 65535) {
		return nil, ErrInvalidListenPort
	}

	// 1. 查找或创建 ArchProcess
	var archProc models.ArchProcess
	if in.ArchProcessID > 0 {
		if err := db.Where("id = ? AND product_id = ?", in.ArchProcessID, agent.ProductID).First(&archProc).Error; err != nil {
			return nil, errors.New("架构进程不存在")
		}
	} else {
		name := strings.TrimSpace(in.Name)
		if name == "" {
			return nil, ErrInvalidProcessName
		}
		if err := db.Where("product_id = ? AND name = ?", agent.ProductID, name).First(&archProc).Error; err != nil {
			groupName := strings.TrimSpace(in.GroupName)
			if groupName == "" {
				groupName = "默认进程组"
			}
			var pgrp models.ArchProcessGroup
			if err := db.Where("product_id = ? AND name = ?", agent.ProductID, groupName).First(&pgrp).Error; err != nil {
				pgrp = models.ArchProcessGroup{
					ProductID: agent.ProductID,
					Code:      fmt.Sprintf("PGRP_%s", strings.ToUpper(strings.ReplaceAll(groupName, " ", "_"))),
					Name:      groupName,
				}
				if err := db.Create(&pgrp).Error; err != nil {
					return nil, err
				}
			}
			cmdPattern := strings.TrimSpace(in.CmdPattern)
			if cmdPattern == "" {
				cmdPattern = "./bin/" + name
			}
			archProc = models.ArchProcess{
				ProductID:         agent.ProductID,
				GroupID:           &pgrp.ID,
				Code:              fmt.Sprintf("PROC_%s", strings.ToUpper(strings.ReplaceAll(name, " ", "_"))),
				Name:              name,
				DefaultListenPort: in.ListenPort,
				DefaultCmdPattern: cmdPattern,
			}
			if err := db.Create(&archProc).Error; err != nil {
				return nil, err
			}
		}
		in.ArchProcessID = archProc.ID
	}

	// 2. N:M 绑定模型下，校验传入的模块元素属于当前产品且非 CONTRACT_LIB
	if agent.Scope == models.ScopeShared && len(in.ModuleIDs) > 0 {
		for _, mid := range in.ModuleIDs {
			_, prof, mErr := archsnap.ResolveAndValidateModuleElement(db, agent.ProductID, uint(mid))
			if mErr != nil {
				return nil, archsnap.ErrModuleNotFound
			}
			if prof != nil && prof.ModuleKind == models.ModuleKindContractLib {
				return nil, archsnap.ErrContractLibNoProcess
			}
		}
	}

	// 3. 计算 EffectiveListenPort 与端口/1:1约束
	effectiveListenPort := archProc.DefaultListenPort
	if in.OverrideListenPort != nil {
		effectiveListenPort = *in.OverrideListenPort
	} else if in.ListenPort > 0 && in.ListenPort != archProc.DefaultListenPort {
		effectiveListenPort = in.ListenPort
		in.OverrideListenPort = &in.ListenPort
	}

	if effectiveListenPort < 0 || effectiveListenPort > 65535 {
		return nil, ErrInvalidListenPort
	}

	csgEndpoint := strings.TrimSpace(in.CSGEndpoint)
	listenIP := strings.TrimSpace(in.ListenIP)

	if effectiveListenPort > 0 {
		var portCount int64
		if err := db.Model(&models.Process{}).Where("agent_id = ? AND csg_endpoint = ? AND effective_listen_port = ?", in.AgentID, csgEndpoint, effectiveListenPort).Count(&portCount).Error; err != nil {
			return nil, err
		}
		if portCount > 0 {
			return nil, ErrDuplicateProcessPort
		}
	}

	var archMountCount int64
	if err := db.Model(&models.Process{}).Where("agent_id = ? AND csg_endpoint = ? AND arch_process_id = ?", in.AgentID, csgEndpoint, in.ArchProcessID).Count(&archMountCount).Error; err != nil {
		return nil, err
	}
	if archMountCount > 0 {
		return nil, ErrDuplicateProcessName
	}

	extraJSON, _ := json.Marshal(in.ExtraDownstreams)
	if in.ExtraDownstreams == nil {
		extraJSON = []byte("[]")
	}

	desiredState := in.ProbeDesiredState
	if desiredState == "" {
		desiredState = models.ProbeDesiredStateArmed
	}
	probeStatus := models.ProbeStatusReady
	if desiredState == models.ProbeDesiredStateDisarmed {
		probeStatus = models.ProbeStatusDisarmed
	}

	proc := &models.Process{
		AgentID:             in.AgentID,
		CSGEndpoint:         csgEndpoint,
		ArchProcessID:       in.ArchProcessID,
		OverrideListenPort:  in.OverrideListenPort,
		EffectiveListenPort: effectiveListenPort,
		OverrideCmdPattern:  strings.TrimSpace(in.OverrideCmdPattern),
		AdvertiseIP:         strings.TrimSpace(in.AdvertiseIP),
		ListenIP:            listenIP,
		ExtraDownstreams:    datatypes.JSON(extraJSON),
		Description:         in.Description,
		ProbeDesiredState:   desiredState,
		ProbeStatus:         probeStatus,
		CreatedBy:           in.OperatorID,
		UpdatedBy:           in.OperatorID,
	}
	if in.CmdPattern != "" && in.CmdPattern != archProc.DefaultCmdPattern && proc.OverrideCmdPattern == "" {
		proc.OverrideCmdPattern = in.CmdPattern
	}

	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(proc).Error; err != nil {
			if strings.Contains(err.Error(), "uk_contract_proc_agent_arch") {
				return ErrDuplicateProcessName
			}
			if strings.Contains(err.Error(), "duplicate") || strings.Contains(err.Error(), "23505") {
				return ErrDuplicateProcessPort
			}
			return err
		}

		if agent.Scope == models.ScopeShared && len(in.ModuleIDs) > 0 {
			for _, mid := range in.ModuleIDs {
				b := models.ModuleProcessBinding{
					ProductID:       agent.ProductID,
					ModuleElementID: uint(mid),
					ArchProcessID:   archProc.ID,
					BindingSource:   models.BindingSourceManual,
					CreatedBy:       in.OperatorID,
				}
				if err := tx.Clauses(clause.OnConflict{
					Columns:   []clause.Column{{Name: "module_element_id"}, {Name: "arch_process_id"}},
					DoNothing: true,
				}).Create(&b).Error; err != nil {
					return err
				}
			}
		}

		// 递增 Agent.MountsRevision
		return tx.Model(&models.Agent{}).Where("id = ?", in.AgentID).
			Update("mounts_revision", gorm.Expr("mounts_revision + 1")).Error
	})
	if err != nil {
		return nil, err
	}

	proc.ArchProcess = &archProc
	proc.FillFromArchProcess()
	return proc, nil
}

// UpdateProcess 更新进程挂载配置
func UpdateProcess(db *gorm.DB, procID uint64, in ProcessInput) (*models.Process, *models.Process, error) {
	for _, ep := range in.ExtraDownstreams {
		if err := validateIPv4Endpoint(ep); err != nil {
			return nil, nil, err
		}
	}

	var before models.Process
	if err := db.Preload("Agent").Preload("ArchProcess.Group").First(&before, procID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrProcessNotFound
		}
		return nil, nil, err
	}
	before.FillFromArchProcess()

	if before.Agent != nil && before.Agent.LeaseType != "" {
		return nil, nil, ErrAgentHasActiveLease
	}

	after := before
	effectiveListenPort := before.EffectiveListenPort
	if in.OverrideListenPort != nil {
		effectiveListenPort = *in.OverrideListenPort
		after.OverrideListenPort = in.OverrideListenPort
	} else if before.ArchProcess != nil {
		if in.ListenPort == before.ArchProcess.DefaultListenPort {
			effectiveListenPort = in.ListenPort
			after.OverrideListenPort = nil
		} else if in.ListenPort >= 0 {
			effectiveListenPort = in.ListenPort
			after.OverrideListenPort = &in.ListenPort
		}
	}

	if effectiveListenPort < 0 || effectiveListenPort > 65535 {
		return nil, nil, ErrInvalidListenPort
	}

	if csgEp := strings.TrimSpace(in.CSGEndpoint); csgEp != "" {
		after.CSGEndpoint = csgEp
	}
	if lip := strings.TrimSpace(in.ListenIP); lip != "" {
		after.ListenIP = lip
	}

	if after.CSGEndpoint != before.CSGEndpoint {
		var dupArch int64
		if err := db.Model(&models.Process{}).Where("agent_id = ? AND csg_endpoint = ? AND id != ? AND arch_process_id = ?", before.AgentID, after.CSGEndpoint, procID, before.ArchProcessID).Count(&dupArch).Error; err != nil {
			return nil, nil, err
		}
		if dupArch > 0 {
			return nil, nil, ErrDuplicateProcessName
		}
	}

	if effectiveListenPort > 0 {
		var portCount int64
		if err := db.Model(&models.Process{}).Where("agent_id = ? AND csg_endpoint = ? AND id != ? AND effective_listen_port = ?", before.AgentID, after.CSGEndpoint, procID, effectiveListenPort).Count(&portCount).Error; err != nil {
			return nil, nil, err
		}
		if portCount > 0 {
			return nil, nil, ErrDuplicateProcessPort
		}
	}

	extraJSON, _ := json.Marshal(in.ExtraDownstreams)
	if in.ExtraDownstreams == nil {
		extraJSON = []byte("[]")
	}

	after.EffectiveListenPort = effectiveListenPort
	if in.OverrideCmdPatternSet {
		after.OverrideCmdPattern = strings.TrimSpace(in.OverrideCmdPattern)
	} else if in.OverrideCmdPattern != "" {
		after.OverrideCmdPattern = in.OverrideCmdPattern
	} else if in.CmdPattern != "" {
		after.OverrideCmdPattern = in.CmdPattern
	}
	after.AdvertiseIP = strings.TrimSpace(in.AdvertiseIP)
	after.ExtraDownstreams = datatypes.JSON(extraJSON)
	if in.ProbeDesiredState != "" {
		after.ProbeDesiredState = in.ProbeDesiredState
	}
	after.Description = in.Description
	after.UpdatedBy = in.OperatorID

	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.Process{}).Where("id = ?", procID).Updates(map[string]interface{}{
			"csg_endpoint":          after.CSGEndpoint,
			"override_listen_port":  after.OverrideListenPort,
			"effective_listen_port": after.EffectiveListenPort,
			"override_cmd_pattern":  after.OverrideCmdPattern,
			"advertise_ip":          after.AdvertiseIP,
			"listen_ip":             after.ListenIP,
			"extra_downstreams":     after.ExtraDownstreams,
			"probe_desired_state":   after.ProbeDesiredState,
			"description":           after.Description,
			"updated_by":            after.UpdatedBy,
		}).Error; err != nil {
			return err
		}

		if len(in.ModuleIDs) > 0 && before.ArchProcessID > 0 {
			pid := uint(0)
			if before.Agent != nil {
				pid = before.Agent.ProductID
			}
			for _, mid := range in.ModuleIDs {
				b := models.ModuleProcessBinding{
					ProductID:       pid,
					ModuleElementID: uint(mid),
					ArchProcessID:   before.ArchProcessID,
					BindingSource:   models.BindingSourceManual,
					CreatedBy:       in.OperatorID,
				}
				if err := tx.Clauses(clause.OnConflict{
					Columns:   []clause.Column{{Name: "module_element_id"}, {Name: "arch_process_id"}},
					DoNothing: true,
				}).Create(&b).Error; err != nil {
					return err
				}
			}
		}

		return tx.Model(&models.Agent{}).Where("id = ?", before.AgentID).
			Update("mounts_revision", gorm.Expr("mounts_revision + 1")).Error
	})
	if err != nil {
		return nil, nil, err
	}

	after.FillFromArchProcess()
	return &before, &after, nil
}

// DeleteProcess 卸载/删除进程挂载实例 (F-12.2 解耦重放，置空任务外键)
func DeleteProcess(db *gorm.DB, procID uint64) (*models.Process, error) {
	var proc models.Process
	if err := db.Preload("Agent").Preload("ArchProcess").First(&proc, procID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrProcessNotFound
		}
		return nil, err
	}
	proc.FillFromArchProcess()

	if proc.Agent != nil && proc.Agent.LeaseType != "" {
		return nil, ErrAgentHasActiveLease
	}

	err := db.Transaction(func(tx *gorm.DB) error {
		// 置空历史重放任务引用 (ON DELETE SET NULL 软解耦)
		if err := tx.Model(&models.ReplayTask{}).Where("source_process_id = ?", procID).Update("source_process_id", nil).Error; err != nil {
			return err
		}
		if err := tx.Model(&models.ReplayTask{}).Where("target_process_id = ?", procID).Update("target_process_id", nil).Error; err != nil {
			return err
		}

		if err := tx.Delete(&proc).Error; err != nil {
			return err
		}

		return tx.Model(&models.Agent{}).Where("id = ?", proc.AgentID).
			Update("mounts_revision", gorm.Expr("mounts_revision + 1")).Error
	})
	if err != nil {
		return nil, err
	}

	return &proc, nil
}
