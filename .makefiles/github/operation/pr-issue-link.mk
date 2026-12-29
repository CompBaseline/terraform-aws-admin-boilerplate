.PHONY: pr-issue-link ## PR と Issue を Development 欄で紐付けて照合（PR=<番号> ISSUE=<番号>）
# host(repo/pr-issue-link): github — origin を読み、ホストの GitHub CLI の認証で Issue と PR を紐付ける。
pr-issue-link: export PR_ISSUE_LINK_PR = $(call literal_value,PR)
pr-issue-link: export PR_ISSUE_LINK_ISSUE = $(call literal_value,ISSUE)
pr-issue-link:
	@$(call RUN_SCRIPT_HOST_ARGS,repo/pr-issue-link) "$$PR_ISSUE_LINK_PR" "$$PR_ISSUE_LINK_ISSUE"
