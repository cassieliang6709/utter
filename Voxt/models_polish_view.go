package main

// Utter's bundled text clean-up model tier section in Settings → Speech models.
// Pure view: reads polishModelsViewState only, no *app or disk access.

import (
	"github.com/egoist/mygo/ui"
	"github.com/sgl-project/sglang-omni/Voxt/internal/i18n"
	"github.com/sgl-project/sglang-omni/Voxt/internal/icons"
)

func polishModelsSection(c *ui.Context, state *polishModelsViewState, actions modelsActions) {
	if state == nil || len(state.Rows) == 0 {
		return
	}
	t := c.Theme()
	colors := tok(t)
	sectionTitle(c, i18n.T("Text polish model"))
	card(c.Key("polish-models")).Children(func() {
		for idx, row := range state.Rows {
			if idx > 0 {
				ui.Box(c.Key("line-" + row.ID)).Height(1).Background(colors.Line).Shrink(0)
			}
			ui.Column(c.Key("polish-" + row.ID)).Gap(px(t, sp2)).Children(func() {
				polishModelRow(c, row, actions)
			})
		}
	})
}

func polishModelRow(c *ui.Context, row polishRowViewState, actions modelsActions) {
	t := c.Theme()
	colors := tok(t)
	ui.Row(c).Gap(px(t, sp3)).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(px(t, 2)).Children(func() {
			ui.Row(c).Gap(px(t, sp2)).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Icon(c, icons.ChatRoundLine.Linear).Size(px(t, 18), px(t, 18)).TextColor(colors.Text2).Shrink(0)
				ui.Text(c, row.Title).FontWeight(600)
				if row.Active {
					tagChip(c, i18n.T("In use"))
				} else if row.Installed {
					statusMark(c, icons.CheckCircle, colors.Success, i18n.T("Installed"))
				}
			})
			caption(c, row.Subtitle)
			caption(c, row.SizeText)
		})
		ui.Row(c.Key("actions")).Gap(px(t, sp2)).Shrink(0).Children(func() {
			polishModelActions(c, row.Actions, actions)
		})
	})
	if row.Progress != nil {
		ui.Progress(c, row.Progress.Fraction).Label(row.Progress.Label)
	}
	if row.Error != nil {
		notice(c, "polish-err", noticeError, row.Error.Message, row.Error.Detail, func() {
			if ui.Button(c.Key("retry"), row.Error.RetryLabel).Clicked() {
				actions.downloadPolishModel(row.ID)
			}
		}, nil)
	}
}

func polishModelActions(c *ui.Context, actions []polishActionViewState, intents modelsActions) {
	for _, action := range actions {
		clicked := false
		switch action.Kind {
		case polishActionDelete:
			clicked = ghostButton(c.Key(string(action.Kind)), action.Label).Label(action.AccessibilityLabel).Clicked()
		case polishActionDownload:
			clicked = secondaryIconButton(c.Key(string(action.Kind)), icons.DownloadMinimalistic, action.Label).Label(action.AccessibilityLabel).Clicked()
		default:
			clicked = ui.Button(c.Key(string(action.Kind)), action.Label).Label(action.AccessibilityLabel).Clicked()
		}
		if !clicked {
			continue
		}
		switch action.Kind {
		case polishActionDownload:
			intents.downloadPolishModel(action.ModelID)
		case polishActionCancel:
			intents.cancelPolishModel(action.ModelID)
		case polishActionUse:
			intents.usePolishModel(action.ModelID)
		case polishActionDelete:
			intents.deletePolishModel(action.ModelID)
		}
	}
}
