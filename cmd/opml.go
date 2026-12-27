package cmd

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"github.com/lmorchard/me-to-markdown/internal/sources"
	"github.com/lmorchard/me-to-markdown/internal/sources/pocketcasts"
	"github.com/spf13/cobra"
)

var opmlCmd = &cobra.Command{
	Use:   "opml",
	Short: "Export Pocket Casts podcast subscriptions as OPML",
	Long: `Fetch subscribed podcasts and folders from Pocket Casts, resolve each
podcast's RSS feed URL, and export the subscription list as an OPML 2.0
document.

By default, Pocket Casts folders are preserved as nested <outline> groups
and unfoldered podcasts are placed at the top level. Pass --flat to emit
a single alphabetically sorted list without folder groupings.`,
	RunE: runOPML,
}

func init() {
	rootCmd.AddCommand(opmlCmd)

	opmlCmd.Flags().StringP("output", "o", "", "Output file (default: stdout)")
	opmlCmd.Flags().Bool("flat", false, "Flatten folder hierarchy into a single list of feeds")
	opmlCmd.Flags().String("title", "Pocket Casts Subscriptions", "OPML document title")
}

func runOPML(cmd *cobra.Command, args []string) error {
	log := GetLogger()

	output, _ := cmd.Flags().GetString("output")
	flat, _ := cmd.Flags().GetBool("flat")
	title, _ := cmd.Flags().GetString("title")

	src, err := sources.BySlug("pocketcasts")
	if err != nil {
		return err
	}
	pc, ok := src.(*pocketcasts.Source)
	if !ok {
		return fmt.Errorf("unexpected pocketcasts source implementation %T", src)
	}

	st, err := GetStore()
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer func() { _ = st.Close() }()

	ctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
	defer cancel()

	subs, err := pc.FetchSubscriptions(ctx, st, GetEnvMap())
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	res, err := pocketcasts.RenderOPML(&buf, subs, pocketcasts.OPMLOptions{
		Title: title,
		Flat:  flat,
	})
	if err != nil {
		return fmt.Errorf("render OPML: %w", err)
	}

	for _, skipped := range res.Skipped {
		log.Warnf("skipped %q (%s): no feed URL returned", skipped.Title, skipped.UUID)
	}

	if err := writeOutput(output, buf.Bytes()); err != nil {
		return fmt.Errorf("write OPML: %w", err)
	}

	if output != "" && output != "-" {
		log.Infof("Wrote %d podcast(s) (%d folder(s)) to %s", res.Exported, res.Folders, output)
	}
	return nil
}
