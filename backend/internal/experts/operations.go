package experts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"magicpodcast/internal/models"
)

// recordOperation 在事务内写一条变更台账。
func recordOperation(tx *gorm.DB, expertID uint, kind, summary, payload string) error {
	row := models.ExpertOperation{ExpertID: expertID, Kind: kind, Summary: summary, Payload: payload}
	if err := tx.Create(&row).Error; err != nil {
		return fmt.Errorf("experts: record operation: %w", err)
	}
	return nil
}

// opMovedAppearance 合并/拆分移动过的出场行。
type opMovedAppearance struct {
	ID           uint   `json:"id"`
	FromAddedVia string `json:"from_added_via"`
	EpisodeID    uint   `json:"episode_id"`
	PersonID     uint   `json:"person_id"`
}

type opPayloadMerge struct {
	SourceID       uint                `json:"source_id"`
	Moved          []opMovedAppearance `json:"moved"`
	Dropped        []uint              `json:"dropped"`
	CopiedAliasIDs []uint              `json:"copied_alias_ids"`
	NameAliasID    *uint               `json:"name_alias_id"`
}

type opPayloadSplit struct {
	TargetID      uint                `json:"target_id"`
	CreatedTarget bool                `json:"created_target"`
	Moves         []opMovedAppearance `json:"moves"`
}

type opPayloadBefore struct {
	Before map[string]any `json:"before"`
}

type opPayloadSeeds struct {
	Seeds []AppearanceSeed `json:"seeds"`
}

// expertRefByID 读取档案（含软删，供合并回滚恢复）。
func (s *Service) expertRefByID(id uint) (*models.Expert, error) {
	var expert models.Expert
	if err := s.db.Unscoped().First(&expert, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrExpertNotFound
		}
		return nil, fmt.Errorf("experts: load expert: %w", err)
	}
	return &expert, nil
}

// PreviewMerge 合并预览。
func (s *Service) PreviewMerge(ctx context.Context, targetID, sourceID uint) (MergePreview, error) {
	if targetID == sourceID {
		return MergePreview{}, fmt.Errorf("%w: 不能合并同一档案", ErrInvalidExpertRequest)
	}
	targetModel, err := s.expertRefByID(targetID)
	if err != nil {
		return MergePreview{}, err
	}
	sourceModel, err := s.expertRefByID(sourceID)
	if err != nil {
		return MergePreview{}, err
	}
	if targetModel.DeletedAt.Valid {
		return MergePreview{}, ErrExpertNotFound
	}
	if sourceModel.DeletedAt.Valid {
		return MergePreview{}, ErrExpertNotFound
	}
	sourceAppearances, err := s.activeAppearances(sourceID)
	if err != nil {
		return MergePreview{}, err
	}
	if err := ensureMovableTracking(s.db.WithContext(ctx), sourceAppearances); err != nil {
		return MergePreview{}, err
	}
	targetAppearances, err := s.activeAppearances(targetID)
	if err != nil {
		return MergePreview{}, err
	}
	targetPairs := map[string]bool{}
	for _, row := range targetAppearances {
		targetPairs[pairKey(row.EpisodeID, row.PersonID)] = true
	}
	seeds := make([]AppearanceSeed, 0, len(sourceAppearances))
	for _, row := range sourceAppearances {
		seeds = append(seeds, AppearanceSeed{EpisodeID: row.EpisodeID, PersonID: row.PersonID})
	}
	previews, err := s.PreviewSeeds(ctx, seeds)
	if err != nil {
		return MergePreview{}, err
	}
	preview := MergePreview{
		Target:       ExpertRef{ID: targetModel.ID, DisplayName: targetModel.DisplayName, Affiliation: targetModel.Affiliation},
		Source:       ExpertRef{ID: sourceModel.ID, DisplayName: sourceModel.DisplayName, Affiliation: sourceModel.Affiliation},
		NameConflict: sourceModel.DisplayName != targetModel.DisplayName,
		Move:         []SeedPreview{},
		Duplicated:   []SeedPreview{},
		Aliases:      []string{},
	}
	for _, row := range previews {
		if targetPairs[pairKey(row.EpisodeID, row.PersonID)] {
			preview.Duplicated = append(preview.Duplicated, row)
		} else {
			preview.Move = append(preview.Move, row)
		}
	}
	aliases, err := s.aliasSet(targetID, sourceID)
	if err != nil {
		return MergePreview{}, err
	}
	preview.Aliases = aliases.target
	if preview.Aliases == nil {
		preview.Aliases = []string{}
	}
	for _, alias := range aliases.sourceOnly {
		preview.Aliases = append(preview.Aliases, alias)
	}
	if preview.NameConflict && !containsString(preview.Aliases, sourceModel.DisplayName) {
		preview.Aliases = append(preview.Aliases, sourceModel.DisplayName)
	}
	if err := s.db.Model(&models.ExpertOperation{}).Where("expert_id = ?", sourceID).Count(&preview.SourceOps).Error; err != nil {
		return MergePreview{}, fmt.Errorf("experts: count source ops: %w", err)
	}
	return preview, nil
}

type aliasSets struct {
	target     []string
	sourceOnly []string
}

func (s *Service) aliasSet(targetID, sourceID uint) (aliasSets, error) {
	var rows []models.ExpertAlias
	if err := s.db.Where("expert_id IN ?", []uint{targetID, sourceID}).Find(&rows).Error; err != nil {
		return aliasSets{}, fmt.Errorf("experts: load aliases: %w", err)
	}
	target := map[string]bool{}
	result := aliasSets{target: []string{}}
	for _, row := range rows {
		if row.ExpertID == targetID {
			if !target[row.Alias] {
				target[row.Alias] = true
				result.target = append(result.target, row.Alias)
			}
		}
	}
	for _, row := range rows {
		if row.ExpertID == sourceID && !target[row.Alias] {
			result.sourceOnly = append(result.sourceOnly, row.Alias)
		}
	}
	return result, nil
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func (s *Service) activeAppearances(expertID uint) ([]models.ExpertAppearance, error) {
	var rows []models.ExpertAppearance
	if err := s.db.Where("expert_id = ? AND status = ?", expertID, models.ExpertAppearanceActive).
		Order("id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("experts: load appearances: %w", err)
	}
	return rows, nil
}

// Merge 把 source 档案并入 target：出场移动、别名并集、来源档案停用（可撤销）。
func (s *Service) Merge(ctx context.Context, targetID, sourceID uint) (ExpertDetail, error) {
	if targetID == sourceID {
		return ExpertDetail{}, fmt.Errorf("%w: 不能合并同一档案", ErrInvalidExpertRequest)
	}
	preview, err := s.PreviewMerge(ctx, targetID, sourceID)
	if err != nil {
		return ExpertDetail{}, err
	}
	if len(preview.Move) == 0 && len(preview.Duplicated) == 0 {
		return ExpertDetail{}, fmt.Errorf("%w: 来源档案没有可合并的出场", ErrInvalidExpertRequest)
	}
	targetModel, err := s.expertRefByID(targetID)
	if err != nil {
		return ExpertDetail{}, err
	}
	sourceModel, err := s.expertRefByID(sourceID)
	if err != nil {
		return ExpertDetail{}, err
	}
	payload := opPayloadMerge{SourceID: sourceID}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var sourceRows []models.ExpertAppearance
		if err := tx.Where("expert_id = ? AND status = ?", sourceID, models.ExpertAppearanceActive).Order("id").Find(&sourceRows).Error; err != nil {
			return fmt.Errorf("experts: load source appearances: %w", err)
		}
		if err := ensureMovableTracking(tx, sourceRows); err != nil {
			return err
		}
		var targetRows []models.ExpertAppearance
		if err := tx.Where("expert_id = ? AND status = ?", targetID, models.ExpertAppearanceActive).Find(&targetRows).Error; err != nil {
			return fmt.Errorf("experts: load target appearances: %w", err)
		}
		targetPairs := map[string]bool{}
		for _, row := range targetRows {
			targetPairs[pairKey(row.EpisodeID, row.PersonID)] = true
		}
		for _, row := range sourceRows {
			if targetPairs[pairKey(row.EpisodeID, row.PersonID)] {
				// 配对已存在于目标：丢弃来源重复行（软删，保留历史）。
				if err := tx.Delete(&row).Error; err != nil {
					return fmt.Errorf("experts: drop duplicate appearance: %w", err)
				}
				payload.Dropped = append(payload.Dropped, row.ID)
				continue
			}
			original := row.AddedVia
			if err := tx.Model(&models.ExpertAppearance{}).Where("id = ?", row.ID).Updates(map[string]any{
				"expert_id": targetID,
				"added_via": "merge",
			}).Error; err != nil {
				return fmt.Errorf("experts: move appearance: %w", err)
			}
			payload.Moved = append(payload.Moved, opMovedAppearance{ID: row.ID, FromAddedVia: original, EpisodeID: row.EpisodeID, PersonID: row.PersonID})
		}
		// 别名并集：来源独有别名复制到目标，记录新产行用于撤销。
		var sourceAliases []models.ExpertAlias
		if err := tx.Where("expert_id = ?", sourceID).Find(&sourceAliases).Error; err != nil {
			return fmt.Errorf("experts: load source aliases: %w", err)
		}
		for _, alias := range sourceAliases {
			var count int64
			if err := tx.Model(&models.ExpertAlias{}).Where("expert_id = ? AND alias = ?", targetID, alias.Alias).Count(&count).Error; err != nil {
				return fmt.Errorf("experts: check alias: %w", err)
			}
			if count > 0 {
				continue
			}
			created := models.ExpertAlias{ExpertID: targetID, Alias: alias.Alias, CreatedAt: s.now()}
			if err := tx.Create(&created).Error; err != nil {
				return fmt.Errorf("experts: copy alias: %w", err)
			}
			payload.CopiedAliasIDs = append(payload.CopiedAliasIDs, created.ID)
		}
		// 来源名与目标不同 → 来源名并入别名。
		if sourceModel.DisplayName != targetModel.DisplayName {
			var count int64
			if err := tx.Model(&models.ExpertAlias{}).Where("expert_id = ? AND alias = ?", targetID, sourceModel.DisplayName).Count(&count).Error; err != nil {
				return fmt.Errorf("experts: check name alias: %w", err)
			}
			if count == 0 {
				created := models.ExpertAlias{ExpertID: targetID, Alias: sourceModel.DisplayName, CreatedAt: s.now()}
				if err := tx.Create(&created).Error; err != nil {
					return fmt.Errorf("experts: add name alias: %w", err)
				}
				payload.NameAliasID = &created.ID
			}
		}
		// 停用来源档案（软删；撤销时恢复）。
		if err := tx.Delete(sourceModel).Error; err != nil {
			return fmt.Errorf("experts: retire source expert: %w", err)
		}
		payloadBytes, _ := json.Marshal(payload)
		summary := fmt.Sprintf("合并「%s」：移动 %d 个出场", sourceModel.DisplayName, len(payload.Moved))
		if len(payload.Dropped) > 0 {
			summary += fmt.Sprintf("，丢弃 %d 个重复", len(payload.Dropped))
		}
		return recordOperation(tx, targetID, models.ExpertOperationMergeExperts, summary, string(payloadBytes))
	})
	if err != nil {
		return ExpertDetail{}, err
	}
	return s.Get(ctx, targetID)
}

// PreviewSplit 拆分预览。
func (s *Service) PreviewSplit(ctx context.Context, expertID uint, request SplitRequest) (SplitPreview, error) {
	moves, err := s.splitMoveRows(expertID, request.AppearanceIDs)
	if err != nil {
		return SplitPreview{}, err
	}
	preview := SplitPreview{CreateTarget: request.TargetExpertID == 0, Move: []SeedPreview{}}
	if request.TargetExpertID > 0 {
		targetModel, err := s.expertRefByID(request.TargetExpertID)
		if err != nil {
			return SplitPreview{}, err
		}
		if targetModel.DeletedAt.Valid {
			return SplitPreview{}, ErrExpertNotFound
		}
		if targetModel.ID == expertID {
			return SplitPreview{}, fmt.Errorf("%w: 目标不能是当前档案", ErrInvalidExpertRequest)
		}
		preview.Target = &ExpertRef{ID: targetModel.ID, DisplayName: targetModel.DisplayName, Affiliation: targetModel.Affiliation}
	}
	if request.NewExpert != nil {
		preview.NewExpert = request.NewExpert
	}
	seeds := make([]AppearanceSeed, 0, len(moves))
	for _, row := range moves {
		seeds = append(seeds, AppearanceSeed{EpisodeID: row.EpisodeID, PersonID: row.PersonID})
	}
	movePreviews, err := s.PreviewSeeds(ctx, seeds)
	if err != nil {
		return SplitPreview{}, err
	}
	preview.Move = movePreviews
	if preview.CreateTarget {
		name := ""
		if request.NewExpert != nil {
			name = request.NewExpert.DisplayName
		}
		if name == "" && len(movePreviews) > 0 {
			name = movePreviews[0].PersonName
		}
		if preview.NewExpert == nil {
			preview.NewExpert = &CreateRequest{DisplayName: name}
		}
	}
	return preview, nil
}

// splitMoveRows 校验拆分候选：必须全部属于当前档案且生效。
func (s *Service) splitMoveRows(expertID uint, appearanceIDs []uint) ([]models.ExpertAppearance, error) {
	ids := make([]uint, 0, len(appearanceIDs))
	seen := map[uint]bool{}
	for _, id := range appearanceIDs {
		if id != 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("%w: 未选择要拆分的出场", ErrInvalidExpertRequest)
	}
	var rows []models.ExpertAppearance
	if err := s.db.Where("id IN ? AND expert_id = ? AND status = ?", ids, expertID, models.ExpertAppearanceActive).
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("experts: load split rows: %w", err)
	}
	if len(rows) != len(ids) {
		return nil, fmt.Errorf("%w: 部分出场不属于当前档案或已移出", ErrInvalidExpertRequest)
	}
	return rows, ensureMovableTracking(s.db, rows)
}

// Split 把选中出场移动到另一档案（已有或新建）。
func (s *Service) Split(ctx context.Context, expertID uint, request SplitRequest) (ExpertDetail, error) {
	moves, err := s.splitMoveRows(expertID, request.AppearanceIDs)
	if err != nil {
		return ExpertDetail{}, err
	}
	targetID := request.TargetExpertID
	createdTarget := false
	if targetID == 0 {
		newRequest := CreateRequest{}
		if request.NewExpert != nil {
			newRequest = *request.NewExpert
		}
		if strings.TrimSpace(newRequest.DisplayName) == "" && len(moves) > 0 {
			seeds := make([]AppearanceSeed, 0, len(moves))
			for _, row := range moves {
				seeds = append(seeds, AppearanceSeed{EpisodeID: row.EpisodeID, PersonID: row.PersonID})
			}
			previews, err := s.PreviewSeeds(ctx, seeds)
			if err != nil {
				return ExpertDetail{}, err
			}
			if len(previews) > 0 {
				newRequest.DisplayName = previews[0].PersonName
			}
		}
		newRequest.Appearances = nil
		var created models.Expert
		err = s.db.Transaction(func(tx *gorm.DB) error {
			created = models.Expert{
				DisplayName:        strings.TrimSpace(newRequest.DisplayName),
				Affiliation:        strings.TrimSpace(newRequest.Affiliation),
				DisambiguationNote: strings.TrimSpace(newRequest.DisambiguationNote),
				Status:             models.ExpertStatusActive,
			}
			if created.DisplayName == "" {
				return fmt.Errorf("%w: 新档案缺少展示名", ErrInvalidExpertRequest)
			}
			if len([]rune(created.DisplayName)) > 200 {
				return fmt.Errorf("%w: 展示名过长", ErrInvalidExpertRequest)
			}
			if err := tx.Create(&created).Error; err != nil {
				return fmt.Errorf("experts: create split target: %w", err)
			}
			return replaceAliases(tx, created.ID, sanitizeAliases(newRequest.Aliases))
		})
		if err != nil {
			return ExpertDetail{}, err
		}
		targetID = created.ID
		createdTarget = true
	} else {
		targetModel, err := s.expertRefByID(targetID)
		if err != nil {
			return ExpertDetail{}, err
		}
		if targetModel.DeletedAt.Valid {
			return ExpertDetail{}, ErrExpertNotFound
		}
		if targetModel.ID == expertID {
			return ExpertDetail{}, fmt.Errorf("%w: 目标不能是当前档案", ErrInvalidExpertRequest)
		}
	}
	payload := opPayloadSplit{TargetID: targetID, CreatedTarget: createdTarget}
	targetName := "新档案"
	if targetModel, err := s.expertRefByID(targetID); err == nil {
		targetName = targetModel.DisplayName
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := ensureMovableTracking(tx, moves); err != nil {
			return err
		}
		for _, row := range moves {
			// 目标已有同配对 → 冲突，保留原状。
			var count int64
			if err := tx.Model(&models.ExpertAppearance{}).
				Where("expert_id = ? AND episode_id = ? AND person_id = ? AND status = ?", targetID, row.EpisodeID, row.PersonID, models.ExpertAppearanceActive).
				Count(&count).Error; err != nil {
				return fmt.Errorf("experts: check split target pair: %w", err)
			}
			if count > 0 {
				return fmt.Errorf("%w: 目标档案已持有同集同人物的出场", ErrExpertConflict)
			}
			original := row.AddedVia
			if err := tx.Model(&models.ExpertAppearance{}).Where("id = ?", row.ID).Updates(map[string]any{
				"expert_id": targetID,
				"added_via": "split",
			}).Error; err != nil {
				return fmt.Errorf("experts: move split appearance: %w", err)
			}
			payload.Moves = append(payload.Moves, opMovedAppearance{ID: row.ID, FromAddedVia: original, EpisodeID: row.EpisodeID, PersonID: row.PersonID})
		}
		payloadBytes, _ := json.Marshal(payload)
		return recordOperation(tx, expertID, models.ExpertOperationSplitAppearances,
			fmt.Sprintf("拆分 %d 个出场到「%s」", len(payload.Moves), targetName), string(payloadBytes))
	})
	if err != nil {
		return ExpertDetail{}, err
	}
	return s.Get(ctx, expertID)
}

// Operations 档案变更台账（新→旧）。
func (s *Service) Operations(ctx context.Context, expertID uint) ([]OperationView, error) {
	_ = ctx
	var expert models.Expert
	if err := s.db.First(&expert, expertID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrExpertNotFound
		}
		return nil, fmt.Errorf("experts: load expert: %w", err)
	}
	var rows []models.ExpertOperation
	if err := s.db.Where("expert_id = ?", expertID).Order("id DESC").Limit(100).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("experts: load operations: %w", err)
	}
	var latestUndoableID uint
	for _, row := range rows {
		if row.UndoneAt == nil && undoableKind(row.Kind) {
			latestUndoableID = row.ID
			break
		}
	}
	views := make([]OperationView, 0, len(rows))
	for _, row := range rows {
		views = append(views, OperationView{
			ID:        row.ID,
			Kind:      row.Kind,
			Summary:   row.Summary,
			CreatedAt: row.CreatedAt,
			UndoneAt:  row.UndoneAt,
			Undoable:  row.ID == latestUndoableID,
		})
	}
	return views, nil
}

func undoableKind(kind string) bool {
	switch kind {
	case models.ExpertOperationUndo, models.ExpertOperationDelete:
		return false
	}
	return true
}

// latestUndoableOperation 最近一条未撤销、可撤销的变更。
func (s *Service) latestUndoableOperation(expertID uint) (*models.ExpertOperation, error) {
	var rows []models.ExpertOperation
	if err := s.db.Where("expert_id = ? AND undone_at IS NULL", expertID).Order("id DESC").Limit(20).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("experts: load operations: %w", err)
	}
	for i := range rows {
		if undoableKind(rows[i].Kind) {
			return &rows[i], nil
		}
	}
	return nil, nil
}

// A single workspace may contain other sessions and saved conclusions.
// Check every owner and any derived work that removing this archive would erase.
func undoDeletionBlocked(db *gorm.DB, expertID uint, op *models.ExpertOperation) (bool, error) {
	target := expertID
	switch op.Kind {
	case models.ExpertOperationSplitAppearances:
		var payload opPayloadSplit
		if err := json.Unmarshal([]byte(op.Payload), &payload); err != nil {
			return true, err
		}
		if !payload.CreatedTarget {
			return false, nil
		}
		target = payload.TargetID
		var changed int64
		if err := db.Model(&models.ExpertOperation{}).Where("expert_id = ? AND id <> ?", target, op.ID).Count(&changed).Error; err != nil {
			return true, err
		}
		if changed > 0 {
			return true, nil
		}
		ids := make([]uint, 0, len(payload.Moves))
		for _, move := range payload.Moves {
			ids = append(ids, move.ID)
		}
		var extra int64
		if err := db.Model(&models.ExpertAppearance{}).Where("expert_id = ? AND id NOT IN ?", target, ids).Count(&extra).Error; err != nil {
			return true, err
		}
		if extra > 0 {
			return true, nil
		}
	case models.ExpertOperationCreate:
	default:
		return false, nil
	}
	for _, row := range expertDependentRecords() {
		var count int64
		if err := db.Unscoped().Model(row).Where("expert_id = ?", target).Limit(1).Count(&count).Error; err != nil {
			return true, err
		}
		if count != 0 {
			return true, nil
		}
	}
	return false, nil
}

// PreviewUndo 撤销预览。
func (s *Service) PreviewUndo(ctx context.Context, expertID uint) (UndoPreview, error) {
	_ = ctx
	if err := s.ensureExpert(expertID); err != nil {
		return UndoPreview{}, err
	}
	op, err := s.latestUndoableOperation(expertID)
	if err != nil {
		return UndoPreview{}, err
	}
	if op == nil {
		return UndoPreview{}, nil
	}
	preview := UndoPreview{Operation: &OperationView{
		ID:        op.ID,
		Kind:      op.Kind,
		Summary:   op.Summary,
		CreatedAt: op.CreatedAt,
		Undoable:  true,
	}}
	switch op.Kind {
	case models.ExpertOperationMergeExperts:
		var payload opPayloadMerge
		if err := json.Unmarshal([]byte(op.Payload), &payload); err == nil {
			for _, moved := range payload.Moved {
				preview.AppearanceIDs = append(preview.AppearanceIDs, moved.ID)
			}
			preview.Effect = fmt.Sprintf("撤销合并：%d 个出场移回原档案，恢复原档案", len(payload.Moved))
		}
	case models.ExpertOperationSplitAppearances:
		var payload opPayloadSplit
		if err := json.Unmarshal([]byte(op.Payload), &payload); err == nil {
			for _, moved := range payload.Moves {
				preview.AppearanceIDs = append(preview.AppearanceIDs, moved.ID)
			}
			preview.Effect = fmt.Sprintf("撤销拆分：%d 个出场移回本档案", len(payload.Moves))
			if payload.CreatedTarget {
				preview.Effect += "；一并移除拆分时新建的空白档案，原节目和单集保留"
			}
		}
	case models.ExpertOperationRemoveAppearance:
		preview.Effect = "撤销移出：恢复该出场关联"
	case models.ExpertOperationAddAppearances:
		preview.Effect = "撤销新增：移除该批新关联的出场"
	case models.ExpertOperationCreate:
		preview.Effect = "撤销建档：删除该档案及其关联出场，原节目和单集保留"
	case models.ExpertOperationUpdateProfile:
		preview.Effect = "撤销修改：恢复修改前的档案资料"
	case models.ExpertOperationSetStatus:
		preview.Effect = "撤销状态变更：恢复此前追踪状态"
	}
	blocked, err := undoDeletionBlocked(s.db.WithContext(ctx), expertID, op)
	if err != nil {
		return UndoPreview{}, err
	}
	if blocked {
		preview.Blocked = true
		preview.Effect = "档案已有新增资料或其他变更。为保留对话、结论和出场归属，已暂停整次撤销。请先核对相关档案。"
	}
	return preview, nil
}

func (s *Service) ensureExpert(expertID uint) error {
	var expert models.Expert
	if err := s.db.First(&expert, expertID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrExpertNotFound
		}
		return fmt.Errorf("experts: load expert: %w", err)
	}
	return nil
}

// Undo applies only the operation the user actually previewed.
func (s *Service) Undo(ctx context.Context, expertID, operationID uint) (ExpertDetail, error) {
	if operationID == 0 {
		return ExpertDetail{}, ErrInvalidExpertRequest
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		scoped := *s
		scoped.db = tx
		if err := scoped.ensureExpert(expertID); err != nil {
			return err
		}
		op, err := scoped.latestUndoableOperation(expertID)
		if err != nil {
			return err
		}
		if op == nil || op.ID != operationID {
			return ErrSourcesChanged
		}
		blocked, err := undoDeletionBlocked(tx, expertID, op)
		if err != nil {
			return err
		}
		if blocked {
			return ErrSourcesChanged
		}
		switch op.Kind {
		case models.ExpertOperationCreate:
			if err := clearExpertData(tx, expertID); err != nil {
				return err
			}
			if err := tx.Where("id = ?", expertID).Delete(&models.Expert{}).Error; err != nil {
				return fmt.Errorf("experts: undo create: %w", err)
			}
			if err := tx.Where("expert_id = ?", expertID).Delete(&models.ExpertAppearance{}).Error; err != nil {
				return fmt.Errorf("experts: undo create appearances: %w", err)
			}
		case models.ExpertOperationAddAppearances:
			var payload opPayloadSeeds
			if err := json.Unmarshal([]byte(op.Payload), &payload); err != nil {
				return fmt.Errorf("experts: decode add payload: %w", err)
			}
			for _, seed := range payload.Seeds {
				if err := tx.Where("expert_id = ? AND episode_id = ? AND person_id = ? AND status = ?",
					expertID, seed.EpisodeID, seed.PersonID, models.ExpertAppearanceActive).
					Delete(&models.ExpertAppearance{}).Error; err != nil {
					return fmt.Errorf("experts: undo add appearance: %w", err)
				}
			}
		case models.ExpertOperationRemoveAppearance:
			var payload struct {
				AppearanceID uint `json:"appearance_id"`
			}
			if err := json.Unmarshal([]byte(op.Payload), &payload); err != nil {
				return fmt.Errorf("experts: decode remove payload: %w", err)
			}
			var row models.ExpertAppearance
			if err := tx.First(&row, payload.AppearanceID).Error; err != nil {
				return fmt.Errorf("experts: undo remove load: %w", err)
			}
			// 撤销前核对配对当前持有者：若（单集,人物）已被其他档案关联，
			// 恢复将造成双重归属，回滚并要求用户重新核对（ADR 0011 排他约定）。
			var taken int64
			if err := tx.Model(&models.ExpertAppearance{}).
				Where("episode_id = ? AND person_id = ? AND expert_id <> ? AND status = ? AND deleted_at IS NULL",
					row.EpisodeID, row.PersonID, expertID, models.ExpertAppearanceActive).
				Count(&taken).Error; err != nil {
				return fmt.Errorf("experts: undo remove holder check: %w", err)
			}
			if taken > 0 {
				return fmt.Errorf("%w: 该出场已被其他档案关联，撤销移出将造成重复归属，请先处理那笔关联", ErrSourcesChanged)
			}
			if err := tx.Model(&models.ExpertAppearance{}).Where("id = ?", payload.AppearanceID).
				Updates(map[string]any{"status": models.ExpertAppearanceActive, "withdrawn_reason": ""}).Error; err != nil {
				return fmt.Errorf("experts: undo remove: %w", err)
			}
		case models.ExpertOperationMergeExperts:
			var payload opPayloadMerge
			if err := json.Unmarshal([]byte(op.Payload), &payload); err != nil {
				return fmt.Errorf("experts: decode merge payload: %w", err)
			}
			for _, moved := range payload.Moved {
				result := tx.Model(&models.ExpertAppearance{}).
					Where("id = ? AND expert_id = ? AND status = ?", moved.ID, expertID, models.ExpertAppearanceActive).
					Updates(map[string]any{"expert_id": payload.SourceID, "added_via": moved.FromAddedVia})
				if result.Error != nil {
					return fmt.Errorf("experts: undo merge move: %w", result.Error)
				}
				if result.RowsAffected != 1 {
					// 出场在合并后被移出/再拆分：撤销无法恢复原状，回滚并要求重新核对。
					return fmt.Errorf("%w: 合并后的出场已被移动，撤销无法恢复原状，请重新核对", ErrSourcesChanged)
				}
			}
			for _, aliasID := range payload.CopiedAliasIDs {
				if err := tx.Where("id = ? AND expert_id = ?", aliasID, expertID).Delete(&models.ExpertAlias{}).Error; err != nil {
					return fmt.Errorf("experts: undo merge alias: %w", err)
				}
			}
			if payload.NameAliasID != nil {
				if err := tx.Where("id = ? AND expert_id = ?", *payload.NameAliasID, expertID).Delete(&models.ExpertAlias{}).Error; err != nil {
					return fmt.Errorf("experts: undo merge name alias: %w", err)
				}
			}
			// 恢复原档案（仅在仍处软删状态时）。
			if err := tx.Unscoped().Model(&models.Expert{}).
				Where("id = ? AND deleted_at IS NOT NULL", payload.SourceID).
				Update("deleted_at", nil).Error; err != nil {
				return fmt.Errorf("experts: undo merge restore source: %w", err)
			}
		case models.ExpertOperationSplitAppearances:
			var payload opPayloadSplit
			if err := json.Unmarshal([]byte(op.Payload), &payload); err != nil {
				return fmt.Errorf("experts: decode split payload: %w", err)
			}
			for _, moved := range payload.Moves {
				result := tx.Model(&models.ExpertAppearance{}).
					Where("id = ? AND expert_id = ? AND status = ?", moved.ID, payload.TargetID, models.ExpertAppearanceActive).
					Updates(map[string]any{"expert_id": expertID, "added_via": moved.FromAddedVia})
				if result.Error != nil {
					return fmt.Errorf("experts: undo split move: %w", result.Error)
				}
				if result.RowsAffected != 1 {
					// 出场在拆分后被移出/再拆分：撤销无法恢复原状，回滚并要求重新核对。
					return fmt.Errorf("%w: 拆分后的出场已被移动，撤销无法恢复原状，请重新核对", ErrSourcesChanged)
				}
			}
			if payload.CreatedTarget {
				// The target and all affected rows were checked in this transaction.
				if err := clearExpertData(tx, payload.TargetID); err != nil {
					return err
				}
				if err := tx.Where("id = ?", payload.TargetID).Delete(&models.Expert{}).Error; err != nil {
					return fmt.Errorf("experts: undo split delete target: %w", err)
				}
				if err := tx.Where("expert_id = ?", payload.TargetID).Delete(&models.ExpertAppearance{}).Error; err != nil {
					return fmt.Errorf("experts: undo split delete target rows: %w", err)
				}
			}
		case models.ExpertOperationUpdateProfile:
			var payload opPayloadBefore
			if err := json.Unmarshal([]byte(op.Payload), &payload); err != nil {
				return fmt.Errorf("experts: decode update payload: %w", err)
			}
			updates := map[string]any{}
			if value, ok := payload.Before["display_name"]; ok {
				updates["display_name"] = value
			}
			if value, ok := payload.Before["affiliation"]; ok {
				updates["affiliation"] = value
			}
			if value, ok := payload.Before["disambiguation_note"]; ok {
				updates["disambiguation_note"] = value
			}
			if len(updates) > 0 {
				if err := tx.Model(&models.Expert{}).Where("id = ?", expertID).Updates(updates).Error; err != nil {
					return fmt.Errorf("experts: undo update: %w", err)
				}
			}
			if rawAliases, ok := payload.Before["aliases"]; ok {
				if list, ok := rawAliases.([]any); ok {
					aliases := make([]string, 0, len(list))
					for _, item := range list {
						if text, ok := item.(string); ok {
							aliases = append(aliases, text)
						}
					}
					if err := replaceAliases(tx, expertID, aliases); err != nil {
						return err
					}
				}
			}
		case models.ExpertOperationSetStatus:
			var payload struct {
				Before string `json:"before"`
				After  string `json:"after"`
			}
			if err := json.Unmarshal([]byte(op.Payload), &payload); err != nil {
				return fmt.Errorf("experts: decode status payload: %w", err)
			}
			if err := tx.Model(&models.Expert{}).Where("id = ?", expertID).Update("status", payload.Before).Error; err != nil {
				return fmt.Errorf("experts: undo status: %w", err)
			}
		case models.ExpertOperationWithdrawStatement:
			var payload struct {
				StatementID uint `json:"statement_id"`
			}
			if err := json.Unmarshal([]byte(op.Payload), &payload); err != nil {
				return fmt.Errorf("experts: decode withdraw payload: %w", err)
			}
			if err := tx.Model(&models.ExpertStatement{}).Where("id = ?", payload.StatementID).
				Updates(map[string]any{"status": models.ExpertStatementActive, "withdrawn_reason": ""}).Error; err != nil {
				return fmt.Errorf("experts: undo withdraw statement: %w", err)
			}
		case models.ExpertOperationRestoreStatement:
			var payload struct {
				StatementID uint `json:"statement_id"`
			}
			if err := json.Unmarshal([]byte(op.Payload), &payload); err != nil {
				return fmt.Errorf("experts: decode restore payload: %w", err)
			}
			if err := tx.Model(&models.ExpertStatement{}).Where("id = ?", payload.StatementID).
				Updates(map[string]any{"status": models.ExpertStatementWithdrawn, "withdrawn_reason": "撤销恢复操作"}).Error; err != nil {
				return fmt.Errorf("experts: undo restore statement: %w", err)
			}
		default:
			return fmt.Errorf("%w: 该变更不支持撤销", ErrInvalidExpertRequest)
		}
		// 标记原操作已撤销，并补一条撤销记录。
		marked := tx.Model(&models.ExpertOperation{}).Where("id = ? AND expert_id = ? AND undone_at IS NULL", op.ID, expertID).Update("undone_at", s.now())
		if marked.Error != nil {
			return fmt.Errorf("experts: mark undone: %w", marked.Error)
		}
		if marked.RowsAffected != 1 {
			return ErrSourcesChanged
		}
		refID := op.ID
		undoRow := models.ExpertOperation{
			ExpertID:       expertID,
			Kind:           models.ExpertOperationUndo,
			Summary:        "撤销：" + op.Summary,
			Payload:        "{}",
			RefOperationID: &refID,
		}
		if err := tx.Create(&undoRow).Error; err != nil {
			return fmt.Errorf("experts: record undo: %w", err)
		}
		return nil
	})
	if err != nil {
		return ExpertDetail{}, err
	}
	// 撤销建档会删除档案本身。
	var count int64
	if err := s.db.Model(&models.Expert{}).Where("id = ?", expertID).Count(&count).Error; err != nil {
		return ExpertDetail{}, err
	}
	if count == 0 {
		return ExpertDetail{}, ErrExpertNotFound
	}
	return s.Get(ctx, expertID)
}
