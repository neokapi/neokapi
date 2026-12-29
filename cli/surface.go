package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/output"
)

// newContextSurfaceCmd creates the `kapi context surface` command group: the surface profiles
// and the allowance per language a project keeps in its context store.
func newContextSurfaceCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "surface",
		Short: "Keep the surface profiles and the allowance per language a project writes for",
		Long: `Keep the surface profiles and the allowance per language in this
project's context store.

A surface profile describes one rendering environment: its form factor, its
modality (screen, notification or speech), and for each slot kind (button,
tab, label, heading, title, toast, notification-title, body) how much text
typically fits in such a slot. You bind a profile to a channel in kapi.yaml with
'surface: <id>'. A block over a profile's guidance is reported, and fails only
where the slot is marked 'fails: true'.

The allowance sets how much longer a translation into a language may run. It
widens every character limit for that language, the surface's guidance and a
slot's hard limit alike.

Every change is recorded in the project's operation log, which 'kapi context
log' shows. No surface profile ships with kapi.`,
		Example: "  kapi context surface new -o phone.yaml\n" +
			"  kapi context surface tokens design.tokens.json --id phone -o phone.yaml\n" +
			"  kapi context surface import phone.yaml\n" +
			"  kapi context surface list\n" +
			"  kapi context surface show phone\n" +
			"  kapi context surface allowance nb 15%",
	}
	cmd.AddCommand(
		newSurfaceNewCmd(),
		newSurfaceImportCmd(a),
		newSurfaceTokensCmd(),
		newSurfaceEditCmd(a),
		newSurfaceListCmd(a),
		newSurfaceShowCmd(a),
		newSurfaceRemoveCmd(a),
		newSurfaceAllowanceCmd(a),
	)
	return cmd
}

func newSurfaceNewCmd() *cobra.Command {
	var out string
	cmd := &cobra.Command{
		Use:   "new",
		Short: "Write a surface profile YAML to fill in",
		Long: `Write a commented surface profile YAML. It contains no numbers: fill in the
lengths that fit your design, then 'kapi context surface import' it.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if out == "" {
				_, err := cmd.OutOrStdout().Write([]byte(host.SurfaceTemplate))
				return err
			}
			if err := os.WriteFile(out, []byte(host.SurfaceTemplate), 0o644); err != nil {
				return fmt.Errorf("write %s: %w", out, err)
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "Wrote %s. Fill it in, then: kapi context surface import %s\n", out, termtext.ShellArg(out))
			return nil
		},
	}
	cmd.Flags().StringVarP(&out, "out", "o", "", "write to a file instead of stdout")
	return NoProject(cmd)
}

func newSurfaceImportCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "import <file.yaml>",
		Short: "Store a surface profile YAML in the project's context store",
		Long: `Read a surface profile YAML and store it in this project's context store,
replacing a profile stored under the same id. A document with no 'id' takes the
file's base name.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := os.ReadFile(args[0])
			if err != nil {
				return fmt.Errorf("read surface profile: %w", err)
			}
			p, err := host.DecodeSurface(data, strings.TrimSuffix(filepath.Base(args[0]), filepath.Ext(args[0])))
			if err != nil {
				return err
			}
			res, err := a.PutSurface(cmd, p)
			if err != nil {
				return err
			}
			return output.Print(cmd, res)
		},
	}
	AddProjectFlag(cmd)
	output.AddFlags(cmd.Flags())
	return cmd
}

func newSurfaceTokensCmd() *cobra.Command {
	var out string
	var opts host.SurfaceTokenOptions
	cmd := &cobra.Command{
		Use:   "tokens <file.tokens.json>",
		Short: "Propose a surface profile from a W3C design tokens file",
		Long: `Read a W3C Design Tokens (DTCG) file and write a surface profile YAML
proposed from it, for you to review before 'kapi context surface import'.

The measure comes from the body text: a typography token's font family and
font size, else fontFamily and font-size tokens, and a dimension named as a
line width (measure, line-width, line-length, content-width, max-width).

Slot guidance comes from component tokens named max-chars, max-length,
max-lines or line-clamp. The slot kind is the outermost group above the token
that matches a component (button, tab, heading), so button.label.max-chars is
the button's.

A rem or an em is read at 16px. The file lists the token behind each number.
Nothing is stored until you import it.`,
		Example: "  kapi context surface tokens design.tokens.json --id phone -o phone.yaml\n" +
			"  kapi context surface import phone.yaml",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := os.ReadFile(args[0])
			if err != nil {
				return fmt.Errorf("read design tokens: %w", err)
			}
			if opts.ID == "" {
				base := filepath.Base(args[0])
				for _, ext := range []string{".json", ".tokens"} {
					base = strings.TrimSuffix(base, ext)
				}
				opts.ID = base
			}
			res, err := host.ProposeSurfaceFromTokens(data, args[0], opts)
			if err != nil {
				return err
			}
			if out == "" {
				return output.Print(cmd, res)
			}
			res.Out = out
			doc, err := res.Document()
			if err != nil {
				return err
			}
			if err := os.WriteFile(out, doc, 0o644); err != nil {
				return fmt.Errorf("write %s: %w", out, err)
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "Wrote %s with %d numbers from %s. Review them, then: kapi context surface import %s\n",
				out, len(res.Sources), args[0], termtext.ShellArg(out))
			return nil
		},
	}
	cmd.Flags().StringVarP(&out, "out", "o", "", "write to a file instead of stdout")
	cmd.Flags().StringVar(&opts.ID, "id", "", "the profile's id (default: the file's base name)")
	cmd.Flags().StringVar(&opts.Name, "name", "", "the profile's display name")
	cmd.Flags().StringVar(&opts.FormFactor, "form-factor", "", "the device class: phone, tablet, desktop, watch, tv, or another slug")
	output.AddFlags(cmd.Flags())
	return NoProject(cmd)
}

func newSurfaceEditCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "edit <id>",
		Short: "Edit a surface profile in your editor",
		Long: `Open a surface profile as YAML in your editor and store what you save.
A document you save unchanged, or an editor that exits with an error, leaves
the store as it was. Your editor is $VISUAL, or $EDITOR when $VISUAL is unset.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			doc, err := a.ShowSurface(cmd, args[0])
			if err != nil {
				return err
			}
			before, err := host.EncodeSurface(doc.Profile)
			if err != nil {
				return err
			}
			after, err := editInEditor(cmd, "kapi-surface-"+args[0]+"-*.yaml", before)
			if err != nil {
				return err
			}
			if string(after) == string(before) {
				fmt.Fprintln(cmd.ErrOrStderr(), "No change.")
				return nil
			}
			p, err := host.DecodeSurface(after, args[0])
			if err != nil {
				return err
			}
			res, err := a.PutSurface(cmd, p)
			if err != nil {
				return err
			}
			return output.Print(cmd, res)
		},
	}
	AddProjectFlag(cmd)
	output.AddFlags(cmd.Flags())
	return cmd
}

// editInEditor writes data to a temporary file outside the project, opens the
// person's editor on it, and returns what they saved. The file is removed.
func editInEditor(cmd *cobra.Command, pattern string, data []byte) ([]byte, error) {
	f, err := os.CreateTemp("", pattern)
	if err != nil {
		return nil, fmt.Errorf("open a file to edit: %w", err)
	}
	path := f.Name()
	defer func() { _ = os.Remove(path) }()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("write the profile to edit: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("write the profile to edit: %w", err)
	}
	if err := host.OpenInEditor(cmd.Context(), cmd, path); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

func newSurfaceListCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the surface profiles and the allowance per language",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			res, err := a.ListSurfaces(cmd)
			if err != nil {
				return err
			}
			return output.Print(cmd, res)
		},
	}
	AddProjectFlag(cmd)
	output.AddFlags(cmd.Flags())
	return cmd
}

func newSurfaceShowCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "show <id>",
		Short: "Print a surface profile as the YAML import reads",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, err := a.ShowSurface(cmd, args[0])
			if err != nil {
				return err
			}
			return output.Print(cmd, res)
		},
	}
	AddProjectFlag(cmd)
	output.AddFlags(cmd.Flags())
	return cmd
}

func newSurfaceRemoveCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remove <id>",
		Short: "Remove a surface profile from the project's context store",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, err := a.RemoveSurface(cmd, args[0])
			if err != nil {
				return err
			}
			return output.Print(cmd, res)
		},
	}
	AddProjectFlag(cmd)
	output.AddFlags(cmd.Flags())
	return cmd
}

func newSurfaceAllowanceCmd(a *App) *cobra.Command {
	var remove bool
	cmd := &cobra.Command{
		Use:   "allowance <lang> [percent]",
		Short: "Set how much longer a translation into a language may run",
		Long: `Set the allowance for a language, as a percentage: 15%, +15% or 15. A
regional tag (nb-NO) falls back to its language, then to "*". A negative
allowance tightens the limit. --remove clears the language's entry.`,
		Example: "  kapi context surface allowance nb 15%\n  kapi context surface allowance '*' 10%\n  kapi context surface allowance de --remove",
		Args:    cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			percent := ""
			if len(args) == 2 {
				percent = args[1]
			} else if !remove {
				return fmt.Errorf("give the percentage (kapi context surface allowance %s 15%%), or --remove", termtext.ShellArg(args[0]))
			}
			res, err := a.SetAllowance(cmd, args[0], percent, remove)
			if err != nil {
				return err
			}
			return output.Print(cmd, res)
		},
	}
	cmd.Flags().BoolVar(&remove, "remove", false, "clear the language's allowance")
	AddProjectFlag(cmd)
	output.AddFlags(cmd.Flags())
	return cmd
}
