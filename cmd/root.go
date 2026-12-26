// SPDX-License-Identifier: MIT

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/charmbracelet/log"
	"github.com/google/go-github/v91/github"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/esacteksab/gh-actlock/githubclient"
	"github.com/esacteksab/gh-actlock/parser"
	"github.com/esacteksab/gh-actlock/utils"
)

// Constants for GitHub workflow directory structure.
const (
	ghDir  = ".github"   // The root directory for GitHub related files
	wfDir  = "workflows" // The subdirectory for workflow YAML files
	actDir = "actions"   // The subdirectory for local actions or composite actions
)

// Variables to hold build information, populated at build time.
var (
	Version string   // Application version
	Date    string   // Build date
	Commit  string   // Git commit hash
	BuiltBy string   // Builder identifier
	Update  bool     // Whether to update SHAs
	Clear   bool     // Whether to clear cache
	Files   []string // Files to process instead of searching .github
	Write   bool     // Whether to overwrite Files instead of printing the result
	Logger  *log.Logger
)

const actlockDebug = "ACTLOCK_DEBUG"

// init is automatically run before the main function.
// It sets the version information for the root command using build-time variables.
func init() {
	// BuildVersion utility formats the version string.
	rootCmd.Version = utils.BuildVersion(Version, Commit, Date, BuiltBy)
	// SetVersionTemplate customizes how the version is printed.
	rootCmd.SetVersionTemplate(`{{printf "Version %s" .Version}}`)
	rootCmd.Flags().BoolVarP(&Update, "update", "u", false, "update SHAs")
	rootCmd.Flags().StringArrayVarP(&Files, "file", "f", nil,
		"process this file instead of .github, and print the result to stdout")
	rootCmd.Flags().BoolVarP(&Write, "write", "w", false,
		"overwrite the --file instead of printing it (allows --file to be repeated)")
}

// Execute adds all child commands to the root command and sets flags appropriately.
// This is called by main.main(). It only needs to happen once to the rootCmd.
//
// Returns: Does not return a value, but exits the program with status code 1 if an error occurs.
func Execute() {
	// Initial Logger -- InfoLevel
	utils.CreateLogger(false)
	// Check ENV VAR for Initial Verbosity
	debugEnvVal := os.Getenv(actlockDebug)
	// Parse bool allows "true", "TRUE", "True", "1"
	initialVerbose, _ := strconv.ParseBool(debugEnvVal)
	// If parsing fails (e.g., empty string), initialVerbose remains false

	// Create logger based on ENV VAR
	utils.CreateLogger(initialVerbose)

	Logger = utils.Logger
	// This log will NOW appear if GH_TP_INIT_DEBUG=true
	Logger.Debugf(
		"Initial logger created in Execute(). Initial Verbose based on %s: %t",
		actlockDebug,
		initialVerbose,
	)
	// Execute the root command. If an error occurs, print it to stderr and exit.
	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}

// rootCmd represents the base command when called without any subcommands.
// It is the entry point for the actlock application.
var rootCmd = &cobra.Command{
	Use:   "actlock",                                                    // How the command is invoked
	Short: "actlock locks GitHub Actions to SHAs for greater security.", // Short description
	// SilenceUsage prevents usage being printed on error (errors are handled explicitly).
	SilenceUsage: true,
	// Without this, 'actlock ci.yml' or a mistyped subcommand would process all of .github.
	Args: func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			cmd.SilenceUsage = false // Show the available commands and flags with this error
			return fmt.Errorf("unknown command or argument %q", args[0])
		}
		return nil
	},
	// Run defines the main logic of the command when it's executed.
	Run: func(_ *cobra.Command, _ []string) {
		if Update {
			Logger.Debugf("Running in update mode: will update actions to latest versions")
		} else {
			Logger.Debugf("Running in pin mode: will pin actions to specific SHAs")
		}
		// Check the files before changing any of them
		if err := validateFiles(Files, Write); err != nil {
			Logger.Fatal(err)
		}

		// context.Background() is the default context, suitable for the top-level command.
		ctx := context.Background()

		// Initialize the GitHub client using the dedicated package.
		client, err := githubclient.NewClient(ctx)
		if err != nil {
			// Log a fatal error and exit if the client cannot be initialized.
			Logger.Fatalf("Failed to initialize GitHub client: %v", err)
		}

		// Without -w, a named file is only printed
		if len(Files) > 0 && !Write {
			if err := printFile(ctx, client, Files[0]); err != nil {
				Logger.Fatalf("❌  Failed to process %s: %v", Files[0], err)
			}
			return
		}

		var totalUpdates, failures int
		if len(Files) > 0 {
			totalUpdates, failures = processNamedFiles(ctx, client, Files)
		} else {
			totalUpdates = processSources(ctx, client)
		}

		// Final summary of total updates made across all files.
		Logger.Printf(
			"Finished processing. Total actions updated across all files: %d",
			totalUpdates,
		)
		if failures > 0 {
			os.Exit(1)
		}
	},
}

// validateFiles checks the --file and --write flags, so that a mistake is reported before any
// file is changed.
//
// - files: The values of the --file flag, which may be empty.
// - write: The value of the --write flag.
//
// Returns: An error if the flags can't be combined or a file can't be processed.
func validateFiles(files []string, write bool) error {
	if write && len(files) == 0 {
		return errors.New(
			"-w/--write requires -f/--file: without --file, files in .github are always overwritten",
		)
	}
	if !write && len(files) > 1 {
		return errors.New(
			"only one -f/--file can be printed: add -w/--write to overwrite the files instead",
		)
	}
	for _, filePath := range files {
		info, err := os.Stat(filePath)
		if err != nil {
			return fmt.Errorf("error reading file: %w", err)
		}
		if info.IsDir() {
			return fmt.Errorf("%q is a directory, not a file", filePath)
		}
	}
	return nil
}

// printFile writes the updated content of a file to stdout, without changing the file. The whole
// content is printed even if there is nothing to update. Log messages go to stderr.
//
// Returns: An error if the file can't be processed, in which case nothing is printed.
func printFile(ctx context.Context, client *github.Client, filePath string) error {
	Logger.Printf("Processing file: %s", filePath)

	content, updated, err := updatedContent(ctx, client, filePath)
	if err != nil {
		return err
	}
	if updated == 0 {
		Logger.Printf("ℹ️  No actions need updating in %s", filePath)
	} else {
		Logger.Printf("Would update %d action(s) in %s. Use -w/--write to save.", updated, filePath)
	}
	_, err = os.Stdout.WriteString(content)
	return err
}

// processNamedFiles updates the files given with --file in place.
//
// Returns: The number of references updated, and the number of files that failed.
func processNamedFiles(
	ctx context.Context,
	client *github.Client,
	files []string,
) (totalUpdates, failures int) {
	for _, filePath := range files {
		updated, err := processFile(ctx, client, "file", filePath)
		if err != nil {
			failures++
		}
		totalUpdates += updated
	}
	return totalUpdates, failures
}

// processSources updates every file found in the default locations under .github.
//
// Returns: The number of references updated.
func processSources(ctx context.Context, client *github.Client) int {
	// Without a .github directory there is nothing to do.
	if _, err := os.Stat(ghDir); err != nil {
		Logger.Fatalf("Error reading GitHub directory '%s': %v", ghDir, err)
	}

	totalUpdates := 0
	for _, src := range sources {
		files, err := src.findFiles()
		if errors.Is(err, fs.ErrNotExist) {
			// Most repositories don't have every directory, so this isn't an error.
			Logger.Debugf("Directory not found, skipping: %s", src.dir)
			continue
		}
		if err != nil {
			Logger.Errorf("Error reading directory '%s': %v", src.dir, err)
			continue
		}
		Logger.Debugf("Found %d %s file(s) in %s", len(files), src.kind, src.dir)

		for _, filePath := range files {
			// Files that were found, rather than named with --file, must be inside the project
			if err := utils.ValidateWorkflowFilePath(filePath); err != nil {
				Logger.Errorf("❌  Failed to process %s: %v", filePath, err)
				continue
			}
			// A failure is already logged, and shouldn't stop the other files
			updated, _ := processFile(ctx, client, src.kind, filePath)
			totalUpdates += updated
		}
	}
	return totalUpdates
}

// source describes a directory to search for files containing 'uses:' references.
type source struct {
	kind      string                 // What the files are, for log messages
	dir       string                 // Directory to search
	recursive bool                   // Whether to descend into subdirectories
	match     func(path string) bool // Optional extra filter, applied to YAML files only
}

// sources lists every location that is searched, in processing order.
var sources = []source{
	// GitHub only loads workflows from the top level of .github/workflows.
	{kind: "workflow", dir: filepath.Join(ghDir, wfDir)},
	// Local actions live in their own directory: .github/actions/<name>/action.yml.
	{kind: "action", dir: filepath.Join(ghDir, actDir), recursive: true, match: isActionMetadata},
	// .github also holds unrelated YAML, such as dependabot.yml and release.yml.
	{kind: "action", dir: ghDir, match: mayContainUses},
}

// findFiles returns the YAML files in the source's directory that pass its filter.
//
// Returns: The matching file paths, and an error if a directory cannot be read.
func (s source) findFiles() ([]string, error) {
	var files []string
	err := filepath.WalkDir(s.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != s.dir && !s.recursive {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		if ext := filepath.Ext(path); ext != ".yml" && ext != ".yaml" {
			Logger.Debugf("Skipping non-YAML file: %s", path)
			return nil
		}
		if s.match != nil && !s.match(path) {
			Logger.Debugf("Skipping non-action file: %s", path)
			return nil
		}
		files = append(files, path)
		return nil
	})
	return files, err
}

// isActionMetadata reports whether path is an action metadata file (action.yml or action.yaml).
func isActionMetadata(path string) bool {
	name := strings.ToLower(filepath.Base(path))
	return name == "action.yml" || name == "action.yaml"
}

// mayContainUses reports whether path is an action metadata file or mentions 'uses:' at all.
func mayContainUses(path string) bool {
	if isActionMetadata(path) {
		return true
	}
	data, err := os.ReadFile(path) //nolint:gosec
	if err != nil {
		Logger.Errorf("❌  Failed to read %s: %v", path, err)
		return false
	}
	return strings.Contains(string(data), "uses:")
}

// processFile updates a single file in place and logs the outcome, including any failure.
//
// Returns: The number of references updated, and an error if the file can't be processed.
func processFile(ctx context.Context, client *github.Client, kind, filePath string) (int, error) {
	Logger.Printf("Processing %s: %s", kind, filePath)

	updated, err := UpdateWorkflowActionSHAs(ctx, client, filePath)
	if err != nil {
		Logger.Errorf("❌  Failed to process %s: %v", filePath, err)
		return 0, err
	}
	if updated == 0 {
		Logger.Printf("ℹ️  No actions needed updating in %s", filePath)
		return 0, nil
	}
	Logger.Printf("✅  Updated %d action(s) in %s", updated, filePath)
	return updated, nil
}

// findUpdatesInNodes recursively searches a YAML node tree for 'uses:' keys,
// processes their values, and populates a map with line numbers requiring updates.
//
// - ctx: The context for API calls, allows for cancellation/timeouts.
// - client: The initialized GitHub client for resolving SHAs.
// - node: The current YAML node being processed.
// - updates: A map where line numbers are keys and the desired new 'uses:' string values are the values.
// - updatesMade: A pointer to an integer counter tracking the total number of updates found.
// Returns: An error if a critical issue occurs during traversal or processing, otherwise nil.
func findUpdatesInNodes(
	ctx context.Context,
	client *github.Client,
	node *yaml.Node,
	updates map[int]string,
	updatesMade *int,
) error {
	// Different processing based on the type of YAML node
	switch node.Kind {
	case yaml.DocumentNode:
		// A document node represents the root of a YAML document. Iterate its content.
		for _, contentNode := range node.Content {
			// Recursively call findUpdatesInNodes on the content node.
			if err := findUpdatesInNodes(ctx, client, contentNode, updates, updatesMade); err != nil {
				return err // Propagate errors from deeper levels.
			}
		}
	case yaml.MappingNode:
		// A mapping node represents key-value pairs (like a dictionary).
		// Content is a slice of nodes: [key1, value1, key2, value2, ...].
		for i := 0; i < len(node.Content); i += 2 {
			keyNode := node.Content[i]     // The key node (e.g., 'uses')
			valueNode := node.Content[i+1] // The value node (e.g., 'actions/checkout@v4')

			// Check if the current key is 'uses' and the value is a simple scalar (a single string).
			if keyNode.Kind == yaml.ScalarNode && keyNode.Value == "uses" &&
				valueNode.Kind == yaml.ScalarNode {
				// Updates replace the rest of the line and end in a comment, which would
				// swallow the closing brace of an inline mapping like '{ uses: a/b@v1 }'.
				if node.Style&yaml.FlowStyle != 0 {
					Logger.Errorf(
						"Inline mapping on line %d is not supported. Skipping 'uses: %s'.",
						valueNode.Line,
						valueNode.Value,
					)
					continue
				}
				// If it's a 'uses:' entry, handle its specific value.
				err := handleUsesValue(ctx, client, valueNode, updates, updatesMade)
				if err != nil {
					// Log the error from handling the 'uses' value but continue processing other parts of the file.
					Logger.Errorf(
						"Error processing 'uses' value on line %d: %v. Skipping this entry.",
						valueNode.Line,
						err,
					)
					// The decision to continue or halt on error here is a design choice.
					// Returning the error (`return err`) would stop processing the current file.
					// Continuing (`continue`) processes other key-value pairs in the same mapping.
					continue // Continue to the next key-value pair in the mapping.
				}
			} else {
				// If the key is not 'uses' or the value is not a scalar (could be a map or list),
				// recursively check the value node for nested 'uses' entries.
				if err := findUpdatesInNodes(ctx, client, valueNode, updates, updatesMade); err != nil {
					return err // Propagate errors from deeper levels.
				}
			}
		}
	case yaml.SequenceNode:
		// A sequence node represents a list (e.g., a list of steps).
		// Iterate through each item in the sequence.
		for _, itemNode := range node.Content {
			// Recursively call findUpdatesInNodes on each item.
			if err := findUpdatesInNodes(ctx, client, itemNode, updates, updatesMade); err != nil {
				return err // Propagate errors from deeper levels.
			}
		}
		// Scalar nodes (simple values) and Alias nodes do not contain nested 'uses' entries,
		// so no recursive call is needed for those kinds.
	}
	return nil // Return nil if traversal of this node and its children completes without a critical error.
}

// handleUsesValue processes a single YAML node representing the value of a 'uses:' key.
// It parses the action reference, resolves the SHA, and adds an entry to the updates map if necessary.
//
// - ctx: The context for API calls.
// - client: The initialized GitHub client.
// - valueNode: The YAML scalar node containing the action string (e.g., "actions/checkout@v4").
// - updates: The map to store line number -> new 'uses:' string mappings.
// - updatesMade: A pointer to an integer counter to increment if an update is added.
// Returns: An error if a significant issue occurs during SHA resolution, otherwise nil.
func handleUsesValue(
	ctx context.Context,
	client *github.Client,
	valueNode *yaml.Node,
	updates map[int]string,
	updatesMade *int,
) error {
	usesValue := valueNode.Value // Get the string value from the node
	lineNum := valueNode.Line    // Get the original line number of this value

	// Check if we have already identified an update for this specific line number
	// This can happen if an alias points to a node containing 'uses', though rare
	// It's a safety check to prevent duplicate processing of the same line
	if _, exists := updates[lineNum]; exists {
		return nil // This line is already scheduled for an update, skip reprocessing
	}

	// Use the parser package to break down the 'uses' string (e.g. owner/repo/action@ref)
	action, err := parser.ParseActionReference(usesValue)
	if err != nil {
		// If parsing fails, log a warning and skip this action reference
		// This is not a fatal error for the entire file
		Logger.Errorf(
			"⚠️ Skipping 'uses: %s' on line %d due to parsing error: %v",
			usesValue,
			lineNum,
			err,
		)
		return nil // Indicate that this specific 'uses' value processing failed non-fatally
	}

	// Local references (./, ../ and $/) have no ref to pin.
	if action.Type == "local" {
		Logger.Debugf("Skipping local reference '%s' on line %d", usesValue, lineNum)
		return nil
	}

	// We are only interested in pinning standard GitHub actions referenced as owner/repo/action@ref.
	// Skip if it's not a 'github' type action (e.g., 'docker://...'), or if any required part is missing.
	// Optionally uncomment the log below for more verbose output on skipped items.
	// log.Printf("Skipping non-GitHub action or incomplete reference: %s", usesValue)
	if action.Type != "github" || action.Name == "" || action.Repo == "" {
		return nil
	}

	return handleGitHubReference(ctx, client, action, valueNode, updates, updatesMade)
}

// handleGitHubReference pins, updates or checks a reference to a GitHub action or reusable
// workflow, depending on the Update flag and whether the reference is already pinned.
//
// - ctx: The context for API calls, allows for cancellation/timeouts.
// - client: The initialized GitHub client for making API requests.
// - action: The parsed action or workflow reference.
// - valueNode: The YAML scalar node containing the reference.
// - updates: A map to store line numbers and their replacement strings.
// - updatesMade: A pointer to an integer counter that tracks the number of updates.
//
// Returns: An error if a critical operation fails, otherwise nil.
func handleGitHubReference(
	ctx context.Context,
	client *github.Client,
	action parser.WorkflowAction,
	valueNode *yaml.Node,
	updates map[int]string,
	updatesMade *int,
) error {
	lineNum := valueNode.Line
	// Check if the ref is already a full SHA
	isSHA := len(action.Ref) == githubclient.SHALength && githubclient.IsHexString(action.Ref)

	comment := valueNode.LineComment

	// Without -u, a pinned reference keeps its SHA and only gains a missing version comment
	if isSHA && !Update {
		if comment != "" {
			return checkVersionComment(ctx, client, action, lineNum, comment)
		}
		return annotatePinnedReference(ctx, client, action, lineNum, updates, updatesMade)
	}

	// Check if it's likely a reusable workflow
	handle := handleActionReference
	if strings.Contains(action.Repo, ".yml") || strings.Contains(action.Repo, ".yaml") {
		handle = handleWorkflowReference
	}
	// With -u, a reference is only finished if it has both the latest SHA and a comment
	isCommentedSHA := isSHA && comment != ""
	err := handle(
		ctx,
		client,
		action,
		valueNode.Value,
		lineNum,
		updates,
		updatesMade,
		isCommentedSHA,
	)
	if err != nil {
		return err
	}
	if _, updated := updates[lineNum]; isCommentedSHA && !updated {
		return checkVersionComment(ctx, client, action, lineNum, comment)
	}
	return nil
}

// checkVersionComment warns if the version in a pinned reference's inline comment isn't the
// version its SHA points to. Comments that don't start with a version are ignored.
//
// - ctx: The context for API calls, allows for cancellation/timeouts.
// - client: The initialized GitHub client for making API requests.
// - action: The parsed action or workflow reference, whose Ref is a full SHA.
// - lineNum: The line number in the file where this reference appears.
// - comment: The inline comment, including the leading '#'.
//
// Returns: An error if the repository's tags cannot be read, otherwise nil.
func checkVersionComment(
	ctx context.Context,
	client *github.Client,
	action parser.WorkflowAction,
	lineNum int,
	comment string,
) error {
	pinned := fmt.Sprintf("%s/%s@%s", action.Name, action.Repo, action.Ref)
	Logger.Debugf(
		"ℹ️  '%s' on line %d already pinned to SHA: %s  %s",
		pinned,
		lineNum,
		action.Ref,
		comment,
	)

	version := githubclient.VersionFromComment(comment)
	if version == "" {
		return nil
	}
	repo, _, _ := strings.Cut(action.Repo, "/")
	matches, actual, err := githubclient.VersionMatchesSHA(
		ctx,
		client,
		action.Name,
		repo,
		action.Ref,
		version,
	)
	if err != nil || matches {
		return err
	}
	if actual == "" {
		actual = "not a tagged version"
	}
	Logger.Warnf(
		"Version comment '%s' on line %d doesn't match '%s', which is %s",
		version,
		lineNum,
		pinned,
		actual,
	)
	return nil
}

// annotatePinnedReference adds the version as an inline comment to a reference that is already
// pinned to a SHA but has no comment. The SHA itself never changes.
//
// - ctx: The context for API calls, allows for cancellation/timeouts.
// - client: The initialized GitHub client for making API requests.
// - action: The parsed action or workflow reference, whose Ref is a full SHA.
// - lineNum: The line number in the file where this reference appears.
// - updates: A map to store line numbers and their replacement strings.
// - updatesMade: A pointer to an integer counter that tracks the number of updates.
//
// Returns: An error if the repository's tags cannot be read, otherwise nil.
func annotatePinnedReference(
	ctx context.Context,
	client *github.Client,
	action parser.WorkflowAction,
	lineNum int,
	updates map[int]string,
	updatesMade *int,
) error {
	pinned := fmt.Sprintf("%s/%s@%s", action.Name, action.Repo, action.Ref)
	// The repo field may include a subpath, such as "repo/path/to/workflow.yml"
	repo, _, _ := strings.Cut(action.Repo, "/")
	tag, err := githubclient.FindTagForSHA(ctx, client, action.Name, repo, action.Ref)
	if err != nil {
		return err
	}
	if tag == "" {
		Logger.Debugf(
			"ℹ️  '%s' on line %d already pinned to SHA: %s (no matching tag)",
			pinned,
			lineNum,
			action.Ref,
		)
		return nil
	}

	Logger.Debugf(
		"ℹ️  '%s' on line %d already pinned to SHA: %s  # %s",
		pinned,
		lineNum,
		action.Ref,
		tag,
	)
	updates[lineNum] = fmt.Sprintf("%s  # %s", pinned, tag)
	*updatesMade++
	return nil
}

// handleWorkflowReference processes a reusable workflow reference and either updates it to the latest version
// or pins it to a specific SHA based on the Update flag. This function handles the specific complexities
// of reusable workflows, which may include subpaths within repositories.
//
// - ctx: The context for API calls, allows for cancellation/timeouts.
// - client: The initialized GitHub client for making API requests.
// - action: The parsed workflow action containing owner, repo, and reference details.
// - usesValue: The original workflow reference string from the workflow file for logging.
// - lineNum: The line number in the workflow file where this workflow reference appears.
// - updates: A map to store line numbers and their replacement strings.
// - updatesMade: A pointer to an integer counter that tracks the number of updates.
// - isCommentedSHA: Whether the current reference is already a full SHA with an inline comment.
//
// Returns: An error if a critical operation fails, otherwise nil.
func handleWorkflowReference(
	ctx context.Context,
	client *github.Client,
	action parser.WorkflowAction, // Use the specific type from parser
	usesValue string, // Original value for logging/context
	lineNum int,
	updates map[int]string,
	updatesMade *int,
	isCommentedSHA bool,
) error {
	owner := action.Name     // Repository owner (user or organization)
	repoField := action.Repo // Repository name potentially with subpath (e.g., "repo/path/to/workflow.yml")
	ref := action.Ref        // Current reference (tag, branch, or SHA)

	// Extract repository name for API calls
	// For reusable workflows, the repo field might contain a path to the workflow file
	// We need to split at the first slash to get just the repo name for API calls
	repoParts := strings.SplitN(repoField, "/", 2) //nolint:mnd
	repoNameForAPI := repoParts[0]                 // Just the repository name without subpath

	// Validate that we were able to extract a repository name
	if repoNameForAPI == "" {
		Logger.Debugf(
			"❌ Could not extract repository name from '%s' for workflow on line %d. Skipping.",
			repoField,
			lineNum,
		)
		return nil // Continue processing other references
	}

	// Construct the full path for the 'uses' string (owner/repo/path)
	// This is the complete reference as it appears in the workflow file
	fullPathForUses := fmt.Sprintf("%s/%s", owner, repoField)

	// --- Workflow Update Mode ---
	// When Update is true, we're finding the latest version and updating all references
	if Update {
		Logger.Debugf("🔍 Finding latest version for workflow: %s (repo: %s/%s) (line %d)",
			fullPathForUses, owner, repoNameForAPI, lineNum)

		// Get the latest reference and its commit SHA for the repository
		latestRef, commitSHA, err := githubclient.GetLatestActionRef(
			ctx,
			client,
			owner,
			repoNameForAPI,
		)
		if err != nil || commitSHA == "" || latestRef == "" {
			// Log an error if latest version discovery fails
			Logger.Errorf(
				"❌ Error finding latest ref/SHA for workflow repo %s/%s: %v. Skipping update for line %d.",
				owner,
				repoNameForAPI,
				err,
				lineNum,
			)
			return nil // Continue processing other references
		}

		// Create the new workflow reference string with SHA + comment
		newUsesValue := fmt.Sprintf("%s@%s  # %s", fullPathForUses, commitSHA, latestRef)

		// Log the update details
		Logger.Debugf(
			"  Updating workflow %s to SHA %s (latest ref: %s)",
			fullPathForUses,
			commitSHA[:8], // Show only first 8 chars of SHA for readability
			latestRef,
		)

		// Check if the workflow is already up-to-date
		if isCommentedSHA && ref == commitSHA {
			// If current reference is already the latest SHA, no update needed
			Logger.Debugf(
				"  Workflow %s already up-to-date with SHA %s (latest ref: %s). No change needed.",
				fullPathForUses,
				commitSHA[:8],
				latestRef,
			)
		} else {
			// Store the update in the map and increment counter
			updates[lineNum] = newUsesValue
			*updatesMade++
		}

		return nil // Successfully processed workflow in update mode

		// --- Workflow Pinning Mode ---
		// When Update is false, we're pinning existing references to their current SHA
	} else {
		// Resolve the branch/ref to use (handles empty refs by finding default branch)
		branchName, originalRefForComment, err := resolveWorkflowRef(ctx, client, owner, repoNameForAPI, ref, fullPathForUses)
		if err != nil {
			// Log an error if we can't resolve the reference
			Logger.Errorf("❌  Skipping pin for workflow '%s' on line %d: %v", usesValue, lineNum, err)
			return nil // Continue processing other references
		}

		// Log the pinning operation
		Logger.Debugf("🔍  Pinning workflow: %s@%s (line %d) (repo: %s)", fullPathForUses, branchName, lineNum, repoNameForAPI)

		// Resolve the branch/ref to its commit SHA
		commitSHA, err := githubclient.ResolveRefToSHA(ctx, client, owner, repoNameForAPI, branchName)
		if err != nil || commitSHA == "" {
			// Log an error if we can't resolve the SHA
			Logger.Errorf("❌  Error resolving ref '%s' to SHA for workflow %s/%s: %v. Skipping update for line %d.",
				branchName, owner, repoNameForAPI, err, lineNum)
			return nil // Continue processing other references
		}

		// Create the new workflow reference string with SHA + comment
		newUsesValue := fmt.Sprintf("%s@%s  # %s", fullPathForUses, commitSHA, originalRefForComment)
		Logger.Debugf("  Pinned workflow %s@%s to SHA %s", fullPathForUses, originalRefForComment, commitSHA[:8])

		// Store the update in the map and increment counter
		updates[lineNum] = newUsesValue
		*updatesMade++

		return nil // Successfully processed workflow in pinning mode
	}
}

// handleActionReference processes a GitHub Action reference and either updates it to the latest version
// or pins it to a specific SHA based on the Update flag. This function handles the core logic
// of determining what changes to make to action references in workflow files.
//
// - ctx: The context for API calls, allows for cancellation/timeouts.
// - client: The initialized GitHub client for making API requests.
// - action: The parsed workflow action containing owner, repo, and reference details.
// - usesValue: The original action reference string from the workflow file for logging.
// - lineNum: The line number in the workflow file where this action reference appears.
// - updates: A map to store line numbers and their replacement strings.
// - updatesMade: A pointer to an integer counter that tracks the number of updates.
// - isCommentedSHA: Whether the current reference is already a full SHA with an inline comment.
//
// Returns: An error if a critical operation fails, otherwise nil.
func handleActionReference(
	ctx context.Context,
	client *github.Client,
	action parser.WorkflowAction, // Use the specific type from parser
	usesValue string, // Original value for logging/context
	lineNum int,
	updates map[int]string,
	updatesMade *int,
	isCommentedSHA bool,
) error {
	owner := action.Name    // Repository owner (user or organization)
	repoName := action.Repo // Repository name without owner prefix potentially with subpath
	ref := action.Ref       // Current reference (tag, branch, or SHA)

	// Extract repository name for API calls
	// For actions with subpaths like "owner/repo/subpath", we just need "repo" for the API
	repoParts := strings.SplitN(repoName, "/", 2) //nolint:mnd
	repoNameForAPI := repoParts[0]                // Just the repository name without subpath

	// Validate that we were able to extract a repository name
	if repoNameForAPI == "" {
		Logger.Debugf(
			"❌ Could not extract repository name from '%s' for action on line %d. Skipping.",
			repoName,
			lineNum,
		)
		return nil // Continue processing other references
	}

	// Construct the full path for the 'uses' string (owner/repo/subpath)
	// This is the complete reference as it appears in the workflow file
	fullPathForUses := fmt.Sprintf("%s/%s", owner, repoName)

	// Check if we're in update mode (updating existing SHAs to latest)
	if Update {
		// Update mode: Find the latest version of the action
		Logger.Debugf("🔍  Finding latest version for action: %s (repo: %s/%s) (line %d)",
			fullPathForUses, owner, repoNameForAPI, lineNum)

		// Get the latest reference and its commit SHA
		latestRef, commitSHA, err := githubclient.GetLatestActionRef(
			ctx,
			client,
			owner,
			repoNameForAPI,
		)
		if err != nil || commitSHA == "" || latestRef == "" {
			// Log an error if we can't find the latest version
			Logger.Errorf(
				"❌  Error finding latest ref/SHA for action %s/%s: %v. Skipping update for line %d.",
				owner,
				repoNameForAPI,
				err,
				lineNum,
			)
			return nil // Continue processing other actions
		}

		// Create the new action reference string with SHA + comment
		newUsesValue := fmt.Sprintf(
			"%s@%s  # %s", // Format: owner/repo/subpath@sha  # ref
			fullPathForUses,
			commitSHA, // Use the full SHA for pinning
			latestRef, // Include latest reference as a comment
		)

		// Log the update details
		Logger.Debugf(
			"  Updating %s@%s to SHA %s (latest ref: %s)",
			fullPathForUses,
			ref,
			commitSHA[:8], // Show only first 8 chars of SHA for readability
			latestRef,
		)

		// Check if the action is already up-to-date
		if isCommentedSHA && ref == commitSHA {
			// If current reference is already the latest SHA, no update needed
			Logger.Debugf(
				"  Action %s already up-to-date with SHA %s (latest ref: %s). No change needed.",
				fullPathForUses,
				commitSHA[:8],
				latestRef,
			)
		} else {
			// Store the update in the map and increment counter
			updates[lineNum] = newUsesValue
			*updatesMade++
		}

		return nil // Successfully processed action in update mode
	} else {
		// Pin mode: Pin existing references to their current SHA

		// Resolve the current reference to its commit SHA
		Logger.Debugf("🔍  Resolving SHA for action: %s (repo: %s/%s) @%s (line %d)",
			fullPathForUses, owner, repoNameForAPI, ref, lineNum)
		commitSHA, err := githubclient.ResolveRefToSHA(ctx, client, owner, repoNameForAPI, ref)
		if err != nil || commitSHA == "" {
			// Log an error if we can't resolve the SHA
			Logger.Errorf("❌  Error resolving ref '%s' to SHA for action %s/%s: %v. Skipping update for line %d.",
				ref, owner, repoNameForAPI, err, lineNum)
			return nil // Continue processing other actions
		}

		// Create the new action reference string with SHA + comment
		newUsesValue := fmt.Sprintf("%s@%s  # %s", fullPathForUses, commitSHA, ref)
		Logger.Debugf("  Pinned action %s@%s to SHA %s", fullPathForUses, ref, commitSHA[:8])

		// Store the update in the map and increment counter
		updates[lineNum] = newUsesValue
		*updatesMade++

		return nil // Successfully processed action in pin mode
	}
}

// resolveWorkflowRef determines the appropriate Git reference to use for a reusable workflow.
// If no reference is provided, it fetches the repository's default branch.
//
// - ctx: The context for API calls, allows for cancellation/timeouts.
// - client: The initialized GitHub client for making API requests.
// - owner: The owner (user or organization) of the GitHub repository.
// - repoNameForAPI: The repository name to use in API calls (without subpaths).
// - currentRef: The current reference specified in the workflow, may be empty.
// - fullPathForUses: The complete "uses" path for logging purposes.
//
// Returns:
//   - string: The resolved branch name (either the provided ref or default branch)
//   - string: The reference to use in comments (for tracking original reference)
//   - error: An error if default branch resolution fails when needed
func resolveWorkflowRef(
	ctx context.Context,
	client *github.Client,
	owner, repoNameForAPI, currentRef, fullPathForUses string,
) (string, string, error) {
	branchName := currentRef
	originalRefForComment := currentRef

	// Check if a reference was provided in the workflow file
	if branchName == "" {
		// No reference specified, so we need to get the default branch
		Logger.Debugf(
			"ℹ️ No ref specified for workflow %s. Resolving default branch for %s/%s.",
			fullPathForUses,
			owner,
			repoNameForAPI,
		)

		// Make an API call to get repository information
		// This will include the default branch name
		repoInfo, _, err := client.Repositories.Get(ctx, owner, repoNameForAPI)
		if err != nil {
			return "", "", fmt.Errorf(
				"error getting repository info for %s/%s to find default branch: %w",
				owner,
				repoNameForAPI,
				err,
			)
		}

		// Verify that the default branch information is available
		// DefaultBranch is a pointer and could be nil, or could point to an empty string
		if repoInfo.DefaultBranch == nil || *repoInfo.DefaultBranch == "" {
			return "", "", fmt.Errorf(
				"could not determine default branch for %s/%s",
				owner,
				repoNameForAPI,
			)
		}

		// Use the default branch as the reference
		branchName = *repoInfo.DefaultBranch

		// Store the default branch name as the original reference for commenting purposes
		// This helps track that we automatically resolved to the default branch
		originalRefForComment = branchName

		Logger.Debugf(
			"  Using default branch '%s' for %s/%s",
			branchName,
			owner,
			repoNameForAPI,
		)
	}

	// Return both the branch to use and the original reference (for comments)
	return branchName, originalRefForComment, nil
}

// ApplyUpdatesToLines takes the original content of a file and a map of line numbers
// to new string values, and reconstructs the content with the specified lines replaced.
// It preserves original line endings and indentation where possible for 'uses:' lines.
//
// - originalContent: The string content of the file before modification.
// - updates: A map where keys are 1-based line numbers and values are the replacement strings.
//
// Returns: The modified content as a string, and an error if processing fails
func applyUpdatesToLines(originalContent string, updates map[int]string) (string, error) {
	// Split the original content into individual lines. strings.Split handles various line endings.
	lines := strings.Split(originalContent, "\n")
	var output strings.Builder
	// Pre-allocate capacity for the output string builder to improve performance,
	// estimating the potential increase in size due to added comments.
	output.Grow(
		len(originalContent) + len(updates)*20,
	) // Rough estimate: 20 characters per update comment.

	// Iterate through the lines, using a 0-based index `i`.
	for i, line := range lines {
		// Calculate the 1-based line number for lookup in the 'updates' map.
		lineNumber := i + 1
		// Check if there is an update specified for the current line number.
		if newUsesValue, ok := updates[lineNumber]; ok {
			// An update exists for this line.
			// Trim whitespace from the beginning of the line to check if it starts with 'uses:'.
			trimmedLine := strings.TrimSpace(line)
			// Verify that the line actually contains 'uses:' somewhere.
			// Handle cases like "- uses:", nested "-  - uses:", or "uses:" with arbitrary indentation.
			if strings.Contains(trimmedLine, "uses:") {
				// Find the index of "uses:" in the original line to preserve exact leading whitespace and any dashes.
				before, _, found := strings.Cut(line, "uses:") // go:build ignore
				if !found {                                    // go:build ignore
					// Fallback: if not found in original line (shouldn't happen since trimmedLine contains it), append original.
					Logger.Debugf(
						"Warning: couldn't locate 'uses:' position on line %d. Appending original.",
						lineNumber,
					)
					output.WriteString(line)
				} else {
					// Replace from the "uses:" token onward with the new value while preserving prefix.
					newLine := before + "uses: " + newUsesValue
					output.WriteString(newLine)
				}
			} else {
				// If an update was mapped to this line number, but the line content doesn't look like
				// a 'uses:' entry, log a warning. This indicates a potential issue with the line
				// number reported by the YAML parser for the 'uses' node. In this case, we append
				// the original line to avoid corrupting the file.
				Logger.Debugf("Warning: Update found for line %d, but line content '%s' does not look like a 'uses:' line. Appending original.", lineNumber, line)
				output.WriteString(line)
			}
		} else {
			// No update for this line, append the original line content.
			output.WriteString(line)
		}

		// Add the newline character back. This is added after each line except potentially the very last one.
		// strings.Split(content, "\n") will produce a final empty string if the original content ended with a newline.
		// We want to preserve the original ending: if the original content ended with a newline, the split results
		// in `len(lines)` items, and the last item is empty. If it didn't end with a newline, `len(lines)` is
		// the number of visual lines, and the last item contains content.
		// The condition `i < len(lines)-1` correctly adds a newline after every line *except* the last one produced by the split.
		if i < len(lines)-1 {
			output.WriteString("\n")
		}
	}

	// Return the accumulated content from the string builder.
	return output.String(), nil
}

// UpdateWorkflowActionSHAs updates the action references in a workflow file and writes the
// result back to the file.
//
// - ctx: The context for API calls, allows for cancellation/timeouts.
// - client: The initialized GitHub client for making API requests.
// - filePath: The path to the workflow file to process.
//
// Returns:
//   - int: The number of actions updated in the file
//   - error: An error if reading, parsing, resolving, or writing fails
func UpdateWorkflowActionSHAs(
	ctx context.Context,
	client *github.Client,
	filePath string,
) (int, error) {
	content, updated, err := updatedContent(ctx, client, filePath)
	if err != nil || updated == 0 {
		return updated, err
	}

	// Write the modified content back to the original file
	// The nolint comments suppress security scanner warnings:
	// - gosec: for using a variable filepath (the caller either validated it or got it from the user)
	// - mnd: for using a "magic number" for file permissions
	err = os.WriteFile( //nolint:gosec //nolint:mnd
		filePath,
		[]byte(content),
		0o640, //nolint:mnd
	)
	if err != nil {
		return updated, fmt.Errorf("error writing updated file %s: %w", filePath, err)
	}
	return updated, nil
}

// updatedContent reads a workflow file, parses its YAML structure, identifies GitHub Actions
// needing SHA pinning, resolves the SHAs, and applies them to the content in memory. It doesn't
// change the file.
//
// - ctx: The context for API calls, allows for cancellation/timeouts.
// - client: The initialized GitHub client for making API requests.
// - filePath: The path to the workflow file to process.
//
// Returns:
//   - string: The whole content of the file, including any updates
//   - int: The number of actions updated in the content
//   - error: An error if reading, parsing or resolving fails
func updatedContent(
	ctx context.Context,
	client *github.Client,
	filePath string,
) (content string, updatesMade int, err error) {
	// Read the file content into memory
	// The nolint:gosec comment suppresses a security scanner warning about using
	// a variable filepath - the caller either validated it or got it from the user
	data, err := os.ReadFile(filePath) //nolint:gosec
	if err != nil {
		return "", 0, fmt.Errorf("error reading file %s: %w", filePath, err)
	}

	// Skip processing if the file is empty
	if len(data) == 0 {
		Logger.Debugf("Skipping empty file: %s", filePath)
		return "", 0, nil // Return 0 updates and no error
	}

	// Parse the workflow YAML into a structured AST (Abstract Syntax Tree)
	// This preserves line numbers and structure for precise updates
	root, err := parser.ParseWorkflowYAML(filePath, data)
	if err != nil {
		return "", 0, err // Return any parsing errors
	}

	// If the parser returned nil (e.g., for an empty document), skip processing
	if root == nil {
		return string(data), 0, nil // Return 0 updates and no error
	}

	// Initialize a map to store the identified updates
	// Keys are line numbers, values are the new 'uses:' strings
	updates := make(map[int]string)

	// Recursively traverse the YAML AST to find 'uses:' keys and populate the updates map
	// We start from the first content node of the root (usually a DocumentNode or MappingNode)
	if len(root.Content) > 0 {
		err = findUpdatesInNodes(ctx, client, root.Content[0], updates, &updatesMade)
		if err != nil {
			// Return the number of updates found before the error and the error itself
			return "", updatesMade, err
		}
	}

	if updatesMade == 0 {
		return string(data), 0, nil
	}

	// Modify the original file content line by line with the updates
	Logger.Debugf("Applying %d update(s) to %s", updatesMade, filePath)
	content, err = applyUpdatesToLines(string(data), updates)
	if err != nil {
		return "", updatesMade, fmt.Errorf(
			"error applying updates to lines for %s: %w",
			filePath,
			err,
		)
	}
	return content, updatesMade, nil
}
