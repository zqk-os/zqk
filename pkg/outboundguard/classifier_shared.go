package outboundguard

import "strings"

func forgeSubcommandAndAction(cc *ClassifiedCommand, args []string) (sub, action string, ok bool) {
	if len(args) < 2 {
		return "", "", false
	}
	sub = args[1]
	cc.Subcommand = sub
	if len(args) >= 3 && !strings.HasPrefix(args[2], "-") {
		action = args[2]
	}
	return sub, action, true
}

func markRegistryPublish(cc *ClassifiedCommand, args []string, fallback string) {
	cc.Subcommand = "publish"
	cc.Kind = KindPublish
	reg := extractFlagValue(args[2:], "--registry")
	if reg != "" {
		cc.Destination = reg
	} else {
		cc.Destination = fallback
	}
}

func markPushPublish(cc *ClassifiedCommand, args []string) bool {
	if len(args) < 2 || args[1] != "push" {
		return false
	}
	cc.Subcommand = "push"
	cc.Kind = KindPublish
	return true
}
