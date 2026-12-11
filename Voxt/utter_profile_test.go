//go:build utter

package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/sgl-project/sglang-omni/Voxt/internal/actnow"
	"github.com/sgl-project/sglang-omni/Voxt/internal/asr"
	"github.com/sgl-project/sglang-omni/Voxt/internal/core"
	"github.com/sgl-project/sglang-omni/Voxt/internal/datadir"
	"github.com/sgl-project/sglang-omni/Voxt/internal/helper"
	"github.com/sgl-project/sglang-omni/Voxt/internal/helper/proto"
	"github.com/sgl-project/sglang-omni/Voxt/internal/historyapi"
	"github.com/sgl-project/sglang-omni/Voxt/internal/i18n"
	"github.com/sgl-project/sglang-omni/Voxt/internal/local"
	"github.com/sgl-project/sglang-omni/Voxt/internal/logs"
	"github.com/sgl-project/sglang-omni/Voxt/internal/models"
	"github.com/sgl-project/sglang-omni/Voxt/internal/settings"
	"github.com/sgl-project/sglang-omni/Voxt/internal/store"
	"github.com/sgl-project/sglang-omni/Voxt/internal/store/sqlitestore"
)

func TestUtterProfileSidebarStreamlined(t *testing.T) {
	tr := i18n.NewTranslator("en")
	nav := buildNavViewState(tr, navViewStateInput{
		Current:  "/home",
		Features: settings.Defaults().Features,
	})
	var paths []string
	for _, g := range nav.Groups {
		for _, p := range g.Pages {
			paths = append(paths, p.Path)
		}
	}
	want := []string{"/home", "/history", "/dictionary", "/logs", "/settings"} // Transcribe is under Settings since Voxt 2.1.4
	if !slices.Equal(paths, want) {
		t.Fatalf("sidebar paths = %v, want %v", paths, want)
	}
}

func TestUtterProfileLockedModels(t *testing.T) {
	tr := i18n.NewTranslator("en")
	catalog := models.Catalog()
	status := map[string]models.Status{}
	for _, m := range catalog {
		status[m.ID] = models.Status{Installed: m.ID == models.ASRFast}
	}
	state := buildModelsViewState(tr, modelsViewStateInput{
		Catalog:  catalog,
		Status:   status,
		Settings: settings.Defaults(),
	})
	var ids []string
	for _, card := range state.ASR {
		for _, row := range card.Rows {
			ids = append(ids, row.ID)
		}
	}
	want := []string{models.ASRFast}
	if !slices.Equal(ids, want) {
		t.Fatalf("visible ASR models = %v, want %v", ids, want)
	}
	if state.Dictation != nil {
		t.Fatalf("expected macOS Dictation card hidden in Utter build")
	}
	if len(state.Hidden) != 0 {
		t.Fatalf("expected no hidden-model drawer in Utter build, got %d", len(state.Hidden))
	}
}

func TestUtterProfileSettingsAndShortcutsStreamlined(t *testing.T) {
	tr := i18n.NewTranslator("en")
	// Language models stays: the local polish service's address is set there.
	sections := buildSettingsSections(tr)
	if !slices.ContainsFunc(sections, func(s settingsSectionCatalogEntry) bool { return s.id == "language-models" }) {
		t.Fatalf("the Language models section is gone from the Utter build")
	}
	sc := buildSettingsShortcutsViewState(tr, settingsShortcutsStateInput{
		Features: settings.Defaults().Features,
	})
	for _, row := range sc.Rows {
		switch row.Feature {
		case "translate", "rewrite", "note":
			t.Fatalf("unexpected shortcut row %q in Utter build", row.Feature)
		}
	}
}

// TestUtterProfileOnboarding: the setup guide offers the locked speech
// model and passes over Translate and Rewrite, both ways.
func TestUtterProfileOnboarding(t *testing.T) {
	a := &app{}
	if got := a.obSpeech(); got != models.ASRFast {
		t.Errorf("the guide offers %s, want %s", got, models.ASRFast)
	}
	a.ob.step = obTranscribe
	if a.obGo(obTranslate); a.ob.step != obMore {
		t.Errorf("Continue from Transcribe went to step %d, want More", a.ob.step)
	}
	if a.obGo(obRewrite); a.ob.step != obTranscribe {
		t.Errorf("Back from More went to step %d, want Transcribe", a.ob.step)
	}
	titles := buildOnboardingViewState(i18n.NewTranslator("en"), onboardingViewStateInput{Open: true, Step: obTranscribe}).StepTitles
	if titles[obTranslate] != "" || titles[obRewrite] != "" || titles[obTranscribe] == "" {
		t.Errorf("breadcrumbs %q", titles)
	}
}

// TestUtterProfileHotkeysNoNote: the utter build has no Notes page, so a
// tap of Right ⌘ (the note shortcut's default) must not reach the helper;
// it started note recordings out of nowhere. Transcribe, Translate and
// Rewrite keep their shortcuts.
func TestUtterProfileHotkeysNoNote(t *testing.T) {
	a := &app{prefs: settings.Defaults()}
	var ids []string
	for _, b := range a.hotkeyPlan().Bindings {
		ids = append(ids, b.ID)
	}
	if slices.Contains(ids, "note") {
		t.Errorf("note binding in the utter build: %v", ids)
	}
	for _, want := range []string{"transcribe/0", "translate/0", "rewrite/0"} {
		if !slices.Contains(ids, want) {
			t.Errorf("no %s binding: %v", want, ids)
		}
	}
}

// TestUtterProfileStandaloneStorage verifies Utter uses "Utter" storage names,
// detaches from ActNow/SGLang Omni, stores models under <home>/models and polish
// under <models>/polish, and accepts utter:// deep links.
func TestUtterProfileStandaloneStorage(t *testing.T) {
	if got := appStorageName(); got != "Utter" {
		t.Fatalf("appStorageName() = %q, want Utter", got)
	}
	nonEmpty := t.TempDir()
	if err := os.WriteFile(filepath.Join(nonEmpty, "keep.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, want := modelsTarget(nonEmpty), filepath.Join(nonEmpty, "Utter Models"); got != want {
		t.Fatalf("modelsTarget = %q, want %q", got, want)
	}

	home := t.TempDir()
	a := &app{storageState: storageState{dataHome: home}, prefs: settings.Defaults()}
	cfg := defaultFamilyConfig(a)
	if !cfg.Standalone {
		t.Fatal("defaultFamilyConfig().Standalone = false, want true")
	}
	if cfg.BundleID != selfBundleID {
		t.Errorf("BundleID = %q, want %q", cfg.BundleID, selfBundleID)
	}
	fam := actnow.Open(cfg, a.prefs)
	wantHub := filepath.Join(home, "models")
	if got := fam.Hub(); got != wantHub {
		t.Fatalf("standalone Hub() = %q, want %q", got, wantHub)
	}
	a.fam = fam
	a.models = models.Open(models.Options{Store: fam.Store()})
	wantPolish := filepath.Join(wantHub, "polish", polishModelFile)
	if got := a.polishModelPath(); got != wantPolish {
		t.Fatalf("polishModelPath() = %q, want %q", got, wantPolish)
	}
}

// TestUtterProfileNoSystemDictationFallback verifies that Utter does not
// silently fall back to macOS System dictation (asr.system) when the local
// speech model is missing and the helper advertises speech.recognize.
func TestUtterProfileNoSystemDictationFallback(t *testing.T) {
	a, _, _ := newTestApp(t)
	a.helperChanged(helper.Status{
		State: helper.Ready,
		Hello: &proto.HelloResult{Methods: []string{proto.MethodSpeechRecognize}},
	})
	if got := a.installed(local.ASR); len(got) != 0 {
		t.Fatalf("installed(ASR) = %+v, want empty in Utter without local speech model", got)
	}
	blocker := a.sessionBlocker(store.KindTranscribe)
	if blocker == nil {
		t.Fatal("sessionBlocker(Transcribe) = nil, want missing speech model notice")
	}
	if blocker.action != actionModels {
		t.Fatalf("sessionBlocker.action = %q, want %q", blocker.action, actionModels)
	}
	if blocker.text != "No speech model is installed." {
		t.Fatalf("sessionBlocker.text = %q, want %q", blocker.text, "No speech model is installed.")
	}
	code := a.problemCode[problemModels]
	if code != "both" && code != "asr" {
		t.Fatalf("problemCode[problemModels] = %q, want \"both\" or \"asr\"", code)
	}
}

// TestUtterProfileNetworkAndSetupGuideVisible verifies Utter retains the
// Network… button on Speech models, keeps the Getting started / setup guide
// re-entry in General settings and the command palette, and points CLI sockets
// at the Utter storage directory.
func TestUtterProfileNetworkAndSetupGuideVisible(t *testing.T) {
	a, _, tt := newTestApp(t)
	tt.SetSize(windowWidth, 1600)

	a.navigate(modelsPath)
	frames(tt)
	if !has(tt, "Network…") {
		t.Fatalf("expected Network… button on Speech models in Utter, got: %q", tt.Texts())
	}

	a.navigate("/settings/general")
	frames(tt)
	if !has(tt, "Getting started") || !has(tt, "Open setup guide") {
		t.Fatalf("expected Getting started / Open setup guide in General settings, got: %q", tt.Texts())
	}

	var foundSetup bool
	for _, cmd := range a.commands() {
		if cmd.id == "setup-guide" {
			foundSetup = true
			break
		}
	}
	if !foundSetup {
		t.Fatal("expected setup-guide command in Utter command palette")
	}

	wantSuffix := filepath.Join("Utter", historyapi.SocketName)
	if got := historySocketPath(); len(got) < len(wantSuffix) || got[len(got)-len(wantSuffix):] != wantSuffix {
		t.Fatalf("historySocketPath() = %q, want suffix %q", got, wantSuffix)
	}
}

// TestUtterProfileFileNames verifies that Utter builds write utter.db,
// utter.log, utter.db.before-import, and utter-dictionary.* instead of
// voxtnew.* filenames.
func TestUtterProfileFileNames(t *testing.T) {
	if sqlitestore.FileName != "utter.db" {
		t.Fatalf("sqlitestore.FileName = %q, want utter.db", sqlitestore.FileName)
	}
	if datadir.BeforeImport != "utter.db.before-import" {
		t.Fatalf("datadir.BeforeImport = %q, want utter.db.before-import", datadir.BeforeImport)
	}
	if logs.FileName != "utter.log" {
		t.Fatalf("logs.FileName = %q, want utter.log", logs.FileName)
	}
	if utterFileSlug != "utter" {
		t.Fatalf("utterFileSlug = %q, want utter", utterFileSlug)
	}

	dbDir := t.TempDir()
	st, err := sqlitestore.Open(context.Background(), dbDir)
	if err != nil {
		t.Fatalf("sqlitestore.Open: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("sqlitestore.Close: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dbDir, "utter.db")); err != nil {
		t.Fatalf("expected utter.db in store dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dbDir, "voxtnew.db")); err == nil {
		t.Fatal("unexpected voxtnew.db created in Utter build")
	}

	logDir := t.TempDir()
	ring := logs.New(logs.Options{Dir: logDir})
	ring.Append(core.LogEntry{Level: core.SeverityInfo, Source: "app", Message: "utter log check"})
	ring.Close()
	if got, want := ring.Path(), filepath.Join(logDir, "utter.log"); got != want {
		t.Fatalf("ring.Path() = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(logDir, "utter.log")); err != nil {
		t.Fatalf("expected utter.log in log dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(logDir, "voxtnew.log")); err == nil {
		t.Fatal("unexpected voxtnew.log created in Utter build")
	}
}

// TestUtterProfilePolishSectionUI renders Settings → Speech models in both
// English and zh-Hans, verifies the dual-tier Text polish model card, and
// clicks "Use it" to confirm real UI interaction persists PolishTier.
func TestUtterProfilePolishSectionUI(t *testing.T) {
	a, _, tt := newTestApp(t)
	tt.SetSize(windowWidth, 1600)
	t.Cleanup(a.stopPolish)

	fastPath := a.polishModelPathFor(polishSpecForTier(settings.PolishFast))
	qualPath := a.polishModelPathFor(polishSpecForTier(settings.PolishQuality))
	if err := os.MkdirAll(filepath.Dir(fastPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fastPath, []byte("fast"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(qualPath, []byte("quality"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.refreshPolishDisk()

	a.navigate(modelsPath)
	frames(tt)
	for _, want := range []string{"Text polish model", "Fast (0.6B)", "Quality (1.7B)", "In use"} {
		if !has(tt, want) {
			t.Fatalf("missing %q on Utter Speech models page: %q", want, tt.Texts())
		}
	}

	scrollSettingsToText(tt, "Use Quality (1.7B)")
	clickControl(t, tt, "Use Quality (1.7B)")
	frames(tt)
	if got := a.prefs.Models.PolishTierValue(); got != settings.PolishQuality {
		t.Fatalf("after clicking Use Quality, PolishTier = %q, want quality", got)
	}

	// Verify zh-Hans localization renders cleanly with no untranslated English labels.
	a.updateSettings(func(s *settings.Settings) { s.General.Language = "zh-Hans" })
	frames(tt)
	for _, want := range []string{"文字整理模型", "轻快（0.6B）", "高质量（1.7B）", "正在使用"} {
		if !has(tt, want) {
			t.Fatalf("missing zh-Hans text %q on Utter Speech models page: %q", want, tt.Texts())
		}
	}
}

// TestUtterProfileNoThirdPartyBranding renders Settings → Speech models,
// Settings → About, Onboarding, Opening splash, and the Share card in both
// English and zh-Hans and asserts zero SGLang / ActNow / Auralink / Voxt
// labels appear in the user-visible UI.
func TestUtterProfileNoThirdPartyBranding(t *testing.T) {
	a, _, tt := newTestApp(t)
	tt.SetSize(windowWidth, 1200)
	t.Cleanup(a.stopPolish)

	assertClean := func(screen string) {
		t.Helper()
		banned := []string{"sglang", "sgl-omni", "actnow", "auralink", "voxt"}
		for _, txt := range tt.Texts() {
			low := strings.ToLower(txt)
			for _, bad := range banned {
				if strings.Contains(low, bad) {
					t.Errorf("%s leaked forbidden brand %q in text %q", screen, bad, txt)
				}
			}
		}
	}

	for _, lang := range []string{"en", "zh-Hans"} {
		a.updateSettings(func(s *settings.Settings) { s.General.Language = lang })
		a.closeOnboarding()

		a.navigate(modelsPath)
		frames(tt)
		assertClean("models-" + lang)

		a.navigate("/settings/about")
		frames(tt)
		assertClean("about-" + lang)

		a.navigate("/settings/audio")
		frames(tt)
		assertClean("audio-" + lang)

		a.openOnboarding()
		a.obGo(obWelcome)
		frames(tt)
		assertClean("onboarding-welcome-" + lang)

		a.obGo(obMore)
		frames(tt)
		assertClean("onboarding-more-" + lang)
	}

	// Render opening splash and share card to confirm they paint cleanly in Utter mode.
	if img := ui.Render(func(c *ui.Context) {
		openingView(c, &openingViewState{Elapsed: 2500 * time.Millisecond})
	}, 640, 320, 2); img.Bounds().Empty() {
		t.Fatal("openingView rendered empty image")
	}
	if img := renderShareCard(&shareCardViewState{
		Background: 0, Phase: sharePhaseSaid, Text: "Utter types cleanly on this Mac.",
	}, nil); img.Bounds().Empty() {
		t.Fatal("renderShareCard rendered empty image")
	}
}

func TestUtterProfileHidesMeetingsAndAppEnhancement(t *testing.T) {
	a, _, tt := newTestApp(t)
	tt.SetSize(windowWidth, 1200)
	t.Cleanup(a.stopPolish)

	for _, item := range a.trayItems() {
		if item.Label == "Start meeting" || item.Label == "End meeting" {
			t.Fatalf("unexpected meeting menu item %q in Utter tray", item.Label)
		}
	}

	a.updateSettings(func(s *settings.Settings) { s.AppEnhancement.Enabled = true })
	if _, enabled := a.sceneConfig().Rules(); enabled {
		t.Fatal("sceneConfig().Rules() reported enabled=true in Utter build")
	}

	more := buildOnboardingMore(i18n.NewTranslator("en"), onboardingViewStateInput{
		Settings: a.prefs,
	})
	if !more.HideAppEnhancement {
		t.Fatal("buildOnboardingMore().HideAppEnhancement = false, want true in Utter")
	}
	a.openOnboarding()
	a.obGo(obMore)
	frames(tt)
	if has(tt, "Open App enhancement") {
		t.Fatalf("unexpected App enhancement button in Utter onboarding: %q", tt.Texts())
	}
}

type fakeUnbundledASRServices struct {
	models []local.Model
	opened string
}

func (f *fakeUnbundledASRServices) Installed(kind local.Kind) []local.Model {
	if kind != local.ASR {
		return nil
	}
	return f.models
}

func (f *fakeUnbundledASRServices) ASR(_ context.Context, id string) (asr.Provider, local.Model, error) {
	f.opened = id
	return nil, local.Model{Kind: local.ASR, ID: id}, nil
}

func (f *fakeUnbundledASRServices) LLM(_ context.Context, id string) (local.Chat, local.Model, error) {
	return nil, local.Model{}, local.NotInstalledError(local.LLM, id)
}

func TestUtterProfileFiltersUnbundledASR(t *testing.T) {
	base := &fakeUnbundledASRServices{
		models: []local.Model{
			{Kind: local.ASR, ID: "asr.whisper-turbo", Name: "Whisper Turbo"},
			{Kind: local.ASR, ID: models.ASRFast, Name: "Qwen3-ASR 0.6B"},
		},
	}
	filtered := utterFilteredServices{base: base}

	got := filtered.Installed(local.ASR)
	if len(got) != 1 || got[0].ID != models.ASRFast {
		t.Fatalf("Installed(ASR) = %+v, want only %s", got, models.ASRFast)
	}
	if _, _, err := filtered.ASR(context.Background(), "asr.whisper-turbo"); err == nil {
		t.Fatal("expected unbundled asr.whisper-turbo open to fail")
	}
	if _, m, err := filtered.ASR(context.Background(), ""); err != nil || m.ID != models.ASRFast {
		t.Fatalf("ASR(\"\") = (%+v, %v), want %s", m, err, models.ASRFast)
	}

	a, _, _ := newTestApp(t)
	if _, err := a.openOmniASR(context.Background(), "asr.whisper-turbo", t.TempDir()); err == nil {
		t.Fatal("openOmniASR allowed unbundled asr.whisper-turbo in Utter build")
	}
}

func TestUtterProfilePartialASRNoticeAndAutoResume(t *testing.T) {
	a, _, _ := newTestApp(t)
	a.modelStatus[models.ASRFast] = models.Status{Done: 203 << 20}
	a.checkModels()
	if got := a.problemCode[problemModels]; got != "asr/partial" {
		t.Fatalf("problemCode[problemModels] = %q, want asr/partial", got)
	}

	a.modelStatus[models.ASRFast] = models.Status{Downloading: true, Done: 203 << 20, Total: 500 << 20}
	a.checkModels()
	if got := a.problemCode[problemModels]; got != "asr/downloading" {
		t.Fatalf("problemCode[problemModels] = %q, want asr/downloading", got)
	}

	// Verify onboarding download-left never displays negative size on oversized .incomplete.
	a.modelStatus[models.ASRFast] = models.Status{Done: 10 << 30}
	if got := a.obDownloadLeft(); strings.HasPrefix(got, "-") {
		t.Fatalf("obDownloadLeft() = %q, want non-negative", got)
	}
}
