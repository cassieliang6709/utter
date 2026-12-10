# Utter for iPhone: design

The app and the keyboard follow `~/.claude/DESIGN.md` and the colours of the Utter landing page (`landing/public/index.html`). One language per screen: Chinese.

## Colours

| Token | Light | Dark | Use |
|---|---|---|---|
| `background` | `#FAF8F5` | `#151413` | Screen and keyboard background |
| `surface` | `#FFFFFF` | `#22201E` | Text area, keys |
| `ink` | `#181715` | `#F3EFE9` | Text |
| `secondaryInk` | `#6B655D` | `#A39C92` | Recognised text, measurements |
| `line` | `#E6E0D6` | `#38342F` | Key borders |
| `accent` | `#C84B31` | `#E0664B` | The talk button, the only primary action |
| `recording` | `#9F2F1A` | `#F07D62` | Talk button while held |

## App

1. The text area fills the screen: the last dictation, editable, so the keyboard can be tried there too. Copy sits under it and only appears when there is text.
2. The talk button is the one primary button, at the bottom where the thumb is. Its label is the state: 按住说话 / 松开结束 / 识别中….
3. The keyboard row is a switch, 键盘听写, with the minutes left while a session runs. When the keyboard has never reported in, the row is 设置键盘 instead and opens Settings.
4. Measurements are folded away under 性能.
5. Removed: the Ready card, the Keyboard section header, the always-open measurements list.

## Keyboard

1. One big key: 按住说话. Held: 松开结束 on the recording colour. After release: 识别中… until the text is inserted.
2. Bottom row: globe (only when iOS asks for it), 空格, 删除 (repeats while held), 换行. Keys with words, except globe and delete, which carry accessibility labels.
3. When the app is not listening, the big key reads 打开 Utter and opens the app; when Full Access is off it reads 开启完全访问.
4. Standard keyboard height (216 pt plus the bottom row), system light and dark.
