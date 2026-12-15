package issue

import "github.com/spf13/cobra"

// IssueCmd is the parent command for all issue operations.
var IssueCmd = &cobra.Command{
	Use:     "issue",
	Aliases: []string{"i"},
	Short:   "Work with issues",
}

func init() {
	IssueCmd.AddCommand(listCmd)
	IssueCmd.AddCommand(viewCmd)
	IssueCmd.AddCommand(createCmd)
	IssueCmd.AddCommand(editCmd)
	IssueCmd.AddCommand(fieldsCmd)
	IssueCmd.AddCommand(transitionCmd)
	IssueCmd.AddCommand(transitionsCmd)
	IssueCmd.AddCommand(rankCmd)
	IssueCmd.AddCommand(moveCmd)
	IssueCmd.AddCommand(worklogAddCmd)
	IssueCmd.AddCommand(worklogListCmd)
	IssueCmd.AddCommand(worklogDeleteCmd)
	IssueCmd.AddCommand(commentAddCmd)
	IssueCmd.AddCommand(commentListCmd)
	IssueCmd.AddCommand(commentEditCmd)
	IssueCmd.AddCommand(commentDeleteCmd)
	IssueCmd.AddCommand(attachmentCmd)
	IssueCmd.AddCommand(linkCmd)
	IssueCmd.AddCommand(linkTypesCmd)
	IssueCmd.AddCommand(linksCmd)
	IssueCmd.AddCommand(linkDeleteCmd)
	IssueCmd.AddCommand(assignCmd)
	IssueCmd.AddCommand(watchCmd)
	IssueCmd.AddCommand(unwatchCmd)
	IssueCmd.AddCommand(watchersCmd)
	IssueCmd.AddCommand(reindexCmd)
	IssueCmd.AddCommand(importCmd)
	IssueCmd.AddCommand(deleteCmd)
}
