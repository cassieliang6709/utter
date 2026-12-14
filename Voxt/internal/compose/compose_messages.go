package compose

import "strings"

// RewriteMessage is Rewrite's user message, in one fixed order: the
// selection, then the box's typed text, then the spoken instruction.
func RewriteMessage(instruction, selection, typed string) string {
	var msg string
	if strings.TrimSpace(selection) != "" {
		msg = wrap("selected_text", selection)
	}
	if strings.TrimSpace(typed) != "" {
		if msg != "" {
			msg += "\n\n"
		}
		msg += wrap("typed_text", typed)
	}
	if msg != "" {
		msg += "\n\n"
	}
	return msg + wrap("instruction", instruction)
}

func wrap(tag, text string) string {
	text = strings.ReplaceAll(strings.TrimSpace(text), "</"+tag+">", "<\\/"+tag+">")
	return "<" + tag + ">\n" + text + "\n</" + tag + ">"
}

// UserMessage wraps the input for the user message.
func UserMessage(text string) string { return wrap("input", text) }
