package main

import (
	"github.com/sgl-project/sglang-omni/Voxt/internal/i18n"
	"github.com/sgl-project/sglang-omni/Voxt/internal/settings"
	"github.com/sgl-project/sglang-omni/Voxt/internal/uitext"
)

type polishActionKind string

const (
	polishActionDownload polishActionKind = "download"
	polishActionCancel   polishActionKind = "cancel"
	polishActionUse      polishActionKind = "use"
	polishActionDelete   polishActionKind = "delete"
)

type polishActionViewState struct {
	Kind               polishActionKind `json:"kind"`
	ModelID            string           `json:"model_id"`
	Label              string           `json:"label"`
	AccessibilityLabel string           `json:"accessibility_label"`
}

type polishRowViewState struct {
	ID          string                  `json:"id"`
	Title       string                  `json:"title"`
	Subtitle    string                  `json:"subtitle"`
	SizeText    string                  `json:"size_text"`
	Installed   bool                    `json:"installed"`
	Active      bool                    `json:"active"`
	Downloading bool                    `json:"downloading"`
	Actions     []polishActionViewState `json:"actions"`
	Progress    *modelProgressViewState `json:"progress,omitempty"`
	Error       *modelErrorViewState    `json:"error,omitempty"`
}

type polishModelsViewState struct {
	Rows []polishRowViewState `json:"rows"`
}

func polishTitleFor(translator *i18n.Translator, spec polishSpec) string {
	if spec.Tier == settings.PolishQuality {
		return translator.T("Quality (1.7B)")
	}
	return translator.T("Fast (0.6B)")
}

func polishSubtitleFor(translator *i18n.Translator, spec polishSpec) string {
	if spec.Tier == settings.PolishQuality {
		return translator.T("Better self-correction and punctuation (16 GB+ RAM)")
	}
	return translator.T("Faster, lower memory")
}

func buildPolishModelsViewState(translator *i18n.Translator, selectedTier string, statuses map[string]polishTierStatus) *polishModelsViewState {
	rows := make([]polishRowViewState, 0, len(polishCatalog))
	for _, spec := range polishCatalog {
		st := statuses[spec.ID]
		title := polishTitleFor(translator, spec)
		active := spec.Tier == selectedTier && st.Installed
		row := polishRowViewState{
			ID:          spec.ID,
			Title:       title,
			Subtitle:    polishSubtitleFor(translator, spec),
			Installed:   st.Installed,
			Active:      active,
			Downloading: st.Downloading,
		}

		switch {
		case st.Downloading:
			total := st.Total
			if total <= 0 {
				total = spec.SizeBytes
			}
			pct := int(st.Done * 100 / max(total, 1))
			row.SizeText = translator.T("Downloading: %s of %s (%d%%)", uitext.HumanBytes(st.Done), uitext.HumanBytes(total), pct)
			row.Progress = &modelProgressViewState{
				Fraction: float64(st.Done) / float64(max(total, 1)),
				Label:    row.SizeText,
			}
			row.Actions = []polishActionViewState{{
				Kind:               polishActionCancel,
				ModelID:            spec.ID,
				Label:              translator.T("Cancel"),
				AccessibilityLabel: translator.T("Cancel downloading %s", title),
			}}
		case st.Installed:
			size := st.SizeOnDisk
			if size <= 0 {
				size = spec.SizeBytes
			}
			row.SizeText = translator.T("%s on disk", uitext.HumanBytes(size))
			if !active {
				row.Actions = append(row.Actions, polishActionViewState{
					Kind:               polishActionUse,
					ModelID:            spec.ID,
					Label:              translator.T("Use it"),
					AccessibilityLabel: translator.T("Use %s", title),
				})
			}
			row.Actions = append(row.Actions, polishActionViewState{
				Kind:               polishActionDelete,
				ModelID:            spec.ID,
				Label:              translator.T("Delete"),
				AccessibilityLabel: translator.T("Delete %s", title),
			})
		default:
			if st.PartBytes > 0 {
				row.SizeText = translator.T("Stopped: %s of %s downloaded", uitext.HumanBytes(st.PartBytes), uitext.HumanBytes(spec.SizeBytes))
			} else {
				row.SizeText = translator.T("%s download", uitext.HumanBytes(spec.SizeBytes))
			}
			if st.Err != "" {
				row.Error = &modelErrorViewState{
					Message:    translator.T("Download failed"),
					Detail:     st.Err,
					RetryLabel: translator.T("Try again"),
				}
			} else {
				label := translator.T("Download")
				if st.PartBytes > 0 {
					label = translator.T("Resume")
				}
				row.Actions = []polishActionViewState{{
					Kind:               polishActionDownload,
					ModelID:            spec.ID,
					Label:              label,
					AccessibilityLabel: translator.T("Download %s", title),
				}}
			}
		}

		rows = append(rows, row)
	}
	return &polishModelsViewState{Rows: rows}
}
