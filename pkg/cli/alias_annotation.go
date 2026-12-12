package cli

import "github.com/spf13/cobra"

// AnnotationAliasOf marks a Cobra command as a declared alias of another canonical command path
// (e.g. "object inspect", "scheduler", "swarm", "feed", "convergence").
// Used by command-tree parity checks (#2773 / #2755) to distinguish intentional declared aliases
// from accidental duplicate command implementations.
const AnnotationAliasOf = "zqk_alias_of"

// DeclareAliasOf annotates cmd as an intentional declared alias of canonicalPath
// without hiding it (used for explicit top-level ergonomics shortcuts).
func DeclareAliasOf(cmd *cobra.Command, canonicalPath string) {
	if cmd == nil {
		return
	}
	if cmd.Annotations == nil {
		cmd.Annotations = make(map[string]string)
	}
	cmd.Annotations[AnnotationAliasOf] = canonicalPath
}

// MarkDeclaredAlias marks cmd as a declared alias of canonicalPath and hides it from parent help
// so duplicate help entries are not shown.
func MarkDeclaredAlias(cmd *cobra.Command, canonicalPath string) {
	if cmd == nil {
		return
	}
	cmd.Hidden = true
	DeclareAliasOf(cmd, canonicalPath)
}

// DeclaredAliasTarget returns the canonical command path if cmd is a declared alias.
func DeclaredAliasTarget(cmd *cobra.Command) string {
	if cmd == nil || cmd.Annotations == nil {
		return ""
	}
	return cmd.Annotations[AnnotationAliasOf]
}

// HasDeclaredAliasAncestor reports whether cmd or any of its ancestors is a declared alias.
func HasDeclaredAliasAncestor(cmd *cobra.Command) bool {
	for cur := cmd; cur != nil; cur = cur.Parent() {
		if DeclaredAliasTarget(cur) != "" {
			return true
		}
	}
	return false
}
