package main

import (
	"context"
	"strings"

	"github.com/sgl-project/sglang-omni/Voxt/internal/asr"
	"github.com/sgl-project/sglang-omni/Voxt/internal/local"
	"github.com/sgl-project/sglang-omni/Voxt/internal/models"
	"github.com/sgl-project/sglang-omni/Voxt/internal/settings"
)

// utterFeatureHidden reports whether feature or page id (without leading "/")
// is hidden in Utter's streamlined UI build, or hidden by user settings.
func utterFeatureHidden(f settings.Features, id string) bool {
	id = strings.TrimPrefix(id, "/")
	if f.IsHidden(id) {
		return true
	}
	if !utterLockedUI {
		return false
	}
	switch id {
	case settings.HideTranslate,
		settings.HideRewrite,
		settings.HideNotes,
		settings.HideMeetings,
		settings.HideAppEnhancement,
		"snippets":
		return true
	}
	return false
}

// utterSpeechModelAllowed reports whether a local speech model is shown in
// Utter's locked-model UI (only Qwen3-ASR 0.6B 4bit; Silero VAD stays internal).
func utterSpeechModelAllowed(id string) bool {
	if !utterLockedUI {
		return true
	}
	return id == models.ASRFast || id == models.VADSilero
}

// utterFilteredServices hides local speech models whose Omni server binaries
// are stripped from the Utter bundle (e.g. Whisper, Parakeet, SenseVoice).
type utterFilteredServices struct {
	base local.Services
}

func (u utterFilteredServices) Installed(kind local.Kind) []local.Model {
	list := u.base.Installed(kind)
	if kind != local.ASR || !utterLockedUI {
		return list
	}
	out := make([]local.Model, 0, len(list))
	for _, m := range list {
		if utterSpeechModelAllowed(m.ID) {
			out = append(out, m)
		}
	}
	return out
}

func (u utterFilteredServices) ASR(ctx context.Context, id string) (asr.Provider, local.Model, error) {
	if utterLockedUI {
		if id == "" {
			list := u.Installed(local.ASR)
			if len(list) == 0 {
				return nil, local.Model{}, local.NotInstalledError(local.ASR, "")
			}
			id = list[0].ID
		} else if !utterSpeechModelAllowed(id) {
			return nil, local.Model{}, local.NotInstalledError(local.ASR, id)
		}
	}
	return u.base.ASR(ctx, id)
}

func (u utterFilteredServices) LLM(ctx context.Context, id string) (local.Chat, local.Model, error) {
	return u.base.LLM(ctx, id)
}

func (u utterFilteredServices) Hold() func() {
	if h, ok := u.base.(local.Holder); ok {
		return h.Hold()
	}
	return func() {}
}
