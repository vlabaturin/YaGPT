package main

import (
	"context"
	"strings"
	"unicode/utf8"
)

func localJarvisText(text string) (string, bool) {
	raw := strings.Trim(strings.ToLower(strings.Join(strings.Fields(text), " ")), " .!?")
	name, phrase, _ := strings.Cut(raw, " ")
	if name != "джарвис" && name != "jarvis" {
		return "", false
	}
	// A truncated transcript must not accidentally match a shorter command.
	if phrase == "" || utf8.RuneCountInString(text) >= 300 {
		return "", true
	}
	return raw, true
}
func (c *client) dispatchJarvis(ctx context.Context, phrase string) {
	if phrase == "" || ctx.Err() != nil {
		c.wake.event("filtered")
		return
	}
	var out commandReply
	err := c.json(ctx, "POST", "/commands", map[string]any{"text": phrase, "execute": true}, &out)
	if err != nil || out.Intent != "jarvis" {
		c.wake.event("turn_failed")
		logWarnf("Jarvis command not confirmed")
		return
	}
	if !out.Executed {
		c.wake.event("filtered")
		return
	}
	c.refreshAlarms()
	c.wake.event("command")
}
