package issue

import (
	"context"
	"fmt"
	"strings"

	"github.com/amplia/jira8/cmd/app"
	"github.com/amplia/jira8/internal/models"
	"github.com/spf13/cobra"
)

var linkCmd = &cobra.Command{
	Use:   "link OUTWARD-KEY INWARD-KEY",
	Short: "Link two issues (e.g. Relates, Blocks, Duplicate)",
	Long: "Create a link between two issues. The first key is the subject of the " +
		"relationship and the second its object (\"OUTWARD <phrase> INWARD\", e.g. " +
		"\"ABC-207 blocks ABC-214\"). For symmetric types like Relates the order is irrelevant.\n\n" +
		"Run 'jira8 issue link-types' to see the available type names.",
	Example: "  jira8 issue link ABC-207 ABC-214 --type \"Relates\"\n" +
		"  jira8 issue link ABC-9 ABC-10 --type \"Blocks\" --comment \"blocked until merge\"",
	Args: cobra.ExactArgs(2),
	RunE: runLink,
}

var linkTypesCmd = &cobra.Command{
	Use:     "link-types",
	Short:   "List the available issue link types",
	Example: "  jira8 issue link-types",
	Args:    cobra.NoArgs,
	RunE:    runLinkTypes,
}

func init() {
	linkCmd.Flags().String("type", "Relates", "Link type name (e.g. Relates, Blocks, Duplicate)")
	linkCmd.Flags().String("comment", "", "Optional comment to add alongside the link")
}

func runLink(cmd *cobra.Command, args []string) error {
	a := app.Get()
	outward, inward := args[0], args[1]
	typeName, _ := cmd.Flags().GetString("type")
	comment, _ := cmd.Flags().GetString("comment")

	// Validate the link type against the configured ones so the user gets a
	// helpful error listing the valid names (same UX as 'issue transition').
	types, err := a.Client.GetIssueLinkTypes(context.Background())
	if err != nil {
		return err
	}
	match := app.MatchByName(types, typeName, linkTypeName)
	if match == nil {
		return fmt.Errorf("link type %q not found; available: %s", typeName, strings.Join(app.Names(types, linkTypeName), ", "))
	}

	if err := a.Client.LinkIssues(context.Background(), linkRequest(match.Name, outward, inward, comment)); err != nil {
		return err
	}

	return app.Done(map[string]string{"outward": outward, "type": match.Name, "inward": inward},
		"Linked %s %s %s", outward, match.Outward, inward)
}

// linkRequest builds the POST /issueLink body that stores "outward <outward
// phrase> inward" (e.g. "ABC-207 blocks ABC-214"). Jira reads that body as
// "inwardIssue <outward phrase> outwardIssue", so the subject goes in
// inwardIssue: the names are the other way round from jira8's arguments.
func linkRequest(typeName, outward, inward, comment string) *models.IssueLinkRequest {
	req := &models.IssueLinkRequest{
		Type:         models.IssueLinkTypeRef{Name: typeName},
		InwardIssue:  models.LinkedIssueRef{Key: outward},
		OutwardIssue: models.LinkedIssueRef{Key: inward},
	}
	if comment != "" {
		req.Comment = &models.IssueLinkComment{Body: comment}
	}
	return req
}

func runLinkTypes(cmd *cobra.Command, args []string) error {
	a := app.Get()
	types, err := a.Client.GetIssueLinkTypes(context.Background())
	if err != nil {
		return err
	}

	if a.Output == "json" {
		return app.OutputJSON(types)
	}

	if len(types) == 0 {
		fmt.Println("No issue link types available.")
		return nil
	}
	fmt.Printf("%s  %s  %s\n",
		headerStyle.Render(fmt.Sprintf("%-16s", "NAME")),
		headerStyle.Render(fmt.Sprintf("%-24s", "OUTWARD")),
		headerStyle.Render("INWARD"),
	)
	for _, t := range types {
		fmt.Printf("%-16s  %-24s  %s\n", t.Name, t.Outward, t.Inward)
	}
	return nil
}

// linkTypeName extracts the name of a link type for app.MatchByName / app.Names.
func linkTypeName(t models.IssueLinkType) string { return t.Name }
