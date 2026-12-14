package mcpserver

import (
	"fmt"
	"slices"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

// exemptOperations are the REST operations no tool performs, each with why: only a credential that no outside
// client holds may call it, or it serves someone other than a caller who signs in.
var exemptOperations = map[string]string{
	"addMySSHKey":        "only a session adds an SSH key",
	"createMyToken":      "only a session makes a personal token",
	"getDeliveryIDToken": "a delivery asks it with its own token",
	"getIssuerDiscovery": "clouds read an organization's ID token issuer, signed in as nobody",
	"getIssuerKeys":      "clouds read an organization's ID token issuer, signed in as nobody",
	"getMyTask":          "an agent's harness asks it with its task's token",
	"getRunIDToken":      "a run asks it with its own token",
	"recordMyTaskSpend":  "a task's model proxy reports with its task's token",
	"reportPageViews":    "the Console's pages report their own views",
	"unshareMyArtifacts": "only a session takes roles on the user",
}

// pendingOperations are the REST operations whose tools are still to come, each with the group of tools that will
// perform it. An operation leaves the list as its tool arrives; the list ends empty.
var pendingOperations = map[string]string{
	// Branches: the next slice's.
	"archiveBranch":               "branches",
	"deleteArchivedBranch":        "branches",
	"describeBranch":              "branches",
	"getArchivedBranch":           "branches",
	"getArchivedBranchDiff":       "branches",
	"getArchivedBranchDiffCounts": "branches",
	"getBranch":                   "branches",
	"getBranchDiff":               "branches",
	"getBranchDiffCounts":         "branches",
	"getDeletedBranch":            "branches",
	"getMarkdownDiff":             "branches",
	"listArchivedBranches":        "branches",
	"listBranches":                "branches",
	"mergeBranch":                 "branches",
	"restoreBranch":               "branches",
	// Conversations and reviews.
	"deleteAgentConversationMessage":        "conversations",
	"deleteAnnotation":                      "conversations",
	"deleteArchivedChatMessage":             "conversations",
	"deleteChatMessage":                     "conversations",
	"deleteIssueChatMessage":                "conversations",
	"deleteOrganizationConversationMessage": "conversations",
	"deleteRepositoryConversationMessage":   "conversations",
	"editAgentConversationMessage":          "conversations",
	"editArchivedChatMessage":               "conversations",
	"editChatMessage":                       "conversations",
	"editIssueChatMessage":                  "conversations",
	"editOrganizationConversationMessage":   "conversations",
	"editRepositoryConversationMessage":     "conversations",
	"listAnnotations":                       "conversations",
	"setAnnotation":                         "conversations",
	"updateAgentConversationThread":         "conversations",
	"updateArchivedChatThread":              "conversations",
	"updateChatThread":                      "conversations",
	"updateIssueChatThread":                 "conversations",
	"updateOrganizationConversationThread":  "conversations",
	"updateRepositoryConversationThread":    "conversations",
	"updateViewedFiles":                     "conversations",
	// Jobs and delivery.
	"cancelRun":                    "jobs",
	"getDelivery":                  "jobs",
	"getDeliveryLog":               "jobs",
	"getDeliveryLogs":              "jobs",
	"getEnvironment":               "jobs",
	"getRun":                       "jobs",
	"getRunLog":                    "jobs",
	"getRunLogs":                   "jobs",
	"getRunSteps":                  "jobs",
	"listArchivedBranchDeliveries": "jobs",
	"listDeliveries":               "jobs",
	"listDeliveryRoots":            "jobs",
	"listDeliveryTargets":          "jobs",
	"listDeliveryTerraformRoots":   "jobs",
	"listEnvironmentObjects":       "jobs",
	"listEnvironments":             "jobs",
	"listRepositoryJobs":           "jobs",
	"listRuns":                     "jobs",
	"pauseEnvironment":             "jobs",
	"postEvent":                    "jobs",
	"redeliver":                    "jobs",
	"reportDeliveryTerraformRoot":  "jobs",
	"rerunRun":                     "jobs",
	"resumeEnvironment":            "jobs",
	"runJob":                       "jobs",
	"startDelivery":                "jobs",
	"startRun":                     "jobs",
	"uploadManifests":              "jobs",
	// Issues.
	"createIssue":       "issues",
	"createLabel":       "issues",
	"deleteIssue":       "issues",
	"deleteLabel":       "issues",
	"getIssue":          "issues",
	"getLabel":          "issues",
	"linkBranch":        "issues",
	"listIssueActivity": "issues",
	"listIssueBranches": "issues",
	"listIssues":        "issues",
	"listLabels":        "issues",
	"unlinkBranch":      "issues",
	"updateIssue":       "issues",
	"updateLabel":       "issues",
	// The rest of the API.
	"acceptInvitation":                     "rest",
	"addArtifactVersion":                   "rest",
	"appendTranscript":                     "rest",
	"approveJoinRequest":                   "rest",
	"assignTask":                           "rest",
	"cancelInvitation":                     "rest",
	"cancelTask":                           "rest",
	"changeMirror":                         "rest",
	"createAPIKey":                         "rest",
	"createAgent":                          "rest",
	"createArtifact":                       "rest",
	"createMirror":                         "rest",
	"createOrganization":                   "rest",
	"createOrganizationArtifact":           "rest",
	"createRepositorySecret":               "rest",
	"createRole":                           "rest",
	"createSecret":                         "rest",
	"decideLogFinding":                     "rest",
	"decideOrganizationPublicationFinding": "rest",
	"decidePublicationFinding":             "rest",
	"declineInvitation":                    "rest",
	"declineJoinRequest":                   "rest",
	"deleteAPIKey":                         "rest",
	"deleteAgent":                          "rest",
	"deleteArtifact":                       "rest",
	"deleteMirror":                         "rest",
	"deleteMySSHKey":                       "rest",
	"deleteOrganization":                   "rest",
	"deleteRepository":                     "rest",
	"deleteRole":                           "rest",
	"deleteSecret":                         "rest",
	"getAgent":                             "rest",
	"getArtifact":                          "rest",
	"getArtifactAccess":                    "rest",
	"getArtifactVersion":                   "rest",
	"getArtifactVersionRaw":                "rest",
	"getHome":                              "rest",
	"getInstallation":                      "rest",
	"getMirror":                            "rest",
	"getMirrorConnection":                  "rest",
	"getMirrorPlan":                        "rest",
	"getModel":                             "rest",
	"getModelProvider":                     "rest",
	"getMyPreferences":                     "rest",
	"getMyUsage":                           "rest",
	"getOrganization":                      "rest",
	"getOrganizationOverview":              "rest",
	"getOrganizationPublicationCheck":      "rest",
	"getOrganizationSpend":                 "rest",
	"getOrganizationUsage":                 "rest",
	"getPublicationCheck":                  "rest",
	"getRaw":                               "rest",
	"getSecret":                            "rest",
	"getTask":                              "rest",
	"getTranscriptEntry":                   "rest",
	"getTreeCommits":                       "rest",
	"getVersion":                           "rest",
	"grantAPIKeyRole":                      "rest",
	"grantRepositoryRole":                  "rest",
	"grantRole":                            "rest",
	"grantSecret":                          "rest",
	"invite":                               "rest",
	"leaveOrganization":                    "rest",
	"listAPIKeys":                          "rest",
	"listAgents":                           "rest",
	"listArtifactVersions":                 "rest",
	"listArtifacts":                        "rest",
	"listBuiltInRoles":                     "rest",
	"listInvitations":                      "rest",
	"listJoinRequests":                     "rest",
	"listLogFindings":                      "rest",
	"listMembers":                          "rest",
	"listMirrorSyncs":                      "rest",
	"listMirrors":                          "rest",
	"listModelProviders":                   "rest",
	"listModels":                           "rest",
	"listMyArtifactAccess":                 "rest",
	"listMyInvitations":                    "rest",
	"listMyJoinRequests":                   "rest",
	"listMySSHKeys":                        "rest",
	"listMySessions":                       "rest",
	"listMyTokens":                         "rest",
	"listOrganizationActivity":             "rest",
	"listOrganizationArtifacts":            "rest",
	"listOrganizationAttention":            "rest",
	"listOrganizationPublicationChecks":    "rest",
	"listPermissions":                      "rest",
	"listPublicationChecks":                "rest",
	"listRepositoryAccess":                 "rest",
	"listRepositoryRoles":                  "rest",
	"listRepositorySecrets":                "rest",
	"listRoles":                            "rest",
	"listSecretAccess":                     "rest",
	"listSecrets":                          "rest",
	"listTasks":                            "rest",
	"listTranscript":                       "rest",
	"removeMember":                         "rest",
	"removeModel":                          "rest",
	"removeModelProvider":                  "rest",
	"replaceSecret":                        "rest",
	"requestToJoin":                        "rest",
	"revokeAPIKeyRole":                     "rest",
	"revokeAPIKeySecret":                   "rest",
	"revokeMySession":                      "rest",
	"revokeMyToken":                        "rest",
	"revokeRepositoryRole":                 "rest",
	"revokeRole":                           "rest",
	"revokeSecret":                         "rest",
	"rotateAPIKey":                         "rest",
	"setAgentImage":                        "rest",
	"setAgentModel":                        "rest",
	"setAgentSecrets":                      "rest",
	"setModel":                             "rest",
	"setModelProvider":                     "rest",
	"setOrganizationVisibility":            "rest",
	"setRepositoryVisibility":              "rest",
	"shareArtifact":                        "rest",
	"shareMyArtifacts":                     "rest",
	"startOrganizationPublicationCheck":    "rest",
	"startPublicationCheck":                "rest",
	"syncMirror":                           "rest",
	"unshareArtifact":                      "rest",
	"updateAgent":                          "rest",
	"updateArtifact":                       "rest",
	"updateMyPreferences":                  "rest",
	"updateOrganization":                   "rest",
	"updateRepository":                     "rest",
	"updateRole":                           "rest",
}

// TestEveryOperationIsAccountedFor holds the tools to the REST API: each of its operations is a tool's, exempt or
// pending, and in one of them alone, so an operation added to the API fails here until someone decides its tool.
func TestEveryOperationIsAccountedFor(t *testing.T) {
	t.Parallel()
	spec, err := contract()
	if err != nil {
		t.Fatalf("contract() = %v", err)
	}
	operations := map[string]bool{}
	for _, item := range spec.Paths.Map() {
		for _, operation := range item.Operations() {
			operations[operationID(operation)] = true
		}
	}
	performed := performedOperations(t)
	for operation := range operations {
		count := 0
		for _, listed := range []map[string]string{performed, exemptOperations, pendingOperations} {
			if listed[operation] != "" {
				count++
			}
		}
		if count != 1 {
			t.Errorf("operation %s is listed %d times among the tools, exemptOperations and pendingOperations; want once: give it a tool, or list it", operation, count)
		}
	}
	for _, listed := range []map[string]string{performed, exemptOperations, pendingOperations} {
		for operation := range listed {
			if !operations[operation] {
				t.Errorf("operation %s is listed, and the REST API has none of that name", operation)
			}
		}
	}
}

// performedOperations are the operations the tools perform, each with its tool's name; it fails t when two tools
// share a name or an operation.
func performedOperations(t *testing.T) map[string]string {
	t.Helper()
	performed := map[string]string{}
	names := map[string]bool{}
	for _, tool := range Tools() {
		if names[tool.Name] {
			t.Errorf("two tools are named %s", tool.Name)
		}
		names[tool.Name] = true
		if other, taken := performed[tool.Operation]; taken {
			t.Errorf("tools %s and %s both perform %s", other, tool.Name, tool.Operation)
		}
		performed[tool.Operation] = tool.Name
	}
	return performed
}

// TestNoOperationTakesANameTwice holds the contract to naming every operation's arguments apart, its own path and
// query parameters and its body's properties, whatever the body's media type, so that each can be a tool's argument:
// a clash fails here when the operation is added, not when its tool comes.
func TestNoOperationTakesANameTwice(t *testing.T) {
	t.Parallel()
	spec, err := contract()
	if err != nil {
		t.Fatalf("contract() = %v", err)
	}
	for _, item := range spec.Paths.Map() {
		for _, operation := range item.Operations() {
			name, err := repeatedArgument(spec, slices.Concat(item.Parameters, operation.Parameters), operation.RequestBody)
			switch {
			case err != nil:
				t.Errorf("reading what %s takes: %v", operationID(operation), err)
			case name != "":
				t.Errorf("%s takes %s twice; name the path parameter after what it identifies", operationID(operation), name)
			}
		}
	}
}

// repeatedArgument is the name an operation takes twice, among its parameters and its body's properties in any of
// the body's media types, or "" when it takes none twice.
func repeatedArgument(spec *openapi3.T, parameters openapi3.Parameters, body *openapi3.RequestBodyRef) (string, error) {
	var bodies []map[string]any
	if body != nil {
		for mediaType, media := range body.Value.Content {
			schema, err := inline(spec, media.Schema)
			if err != nil {
				return "", fmt.Errorf("reading its %s body: %w", mediaType, err)
			}
			object, _ := schema.(map[string]any)
			properties, _ := object["properties"].(map[string]any)
			bodies = append(bodies, properties)
		}
	}
	if len(bodies) == 0 {
		bodies = append(bodies, nil)
	}
	for _, properties := range bodies {
		seen := map[string]bool{}
		for _, p := range parameters {
			if seen[p.Value.Name] {
				return p.Value.Name, nil
			}
			seen[p.Value.Name] = true
		}
		for propertyName := range properties {
			if seen[propertyName] {
				return propertyName, nil
			}
		}
	}
	return "", nil
}

// TestRepeatedArgument checks repeatedArgument on a contract of its own, whose bodies come in each media type the
// REST API's do.
func TestRepeatedArgument(t *testing.T) {
	t.Parallel()
	spec, err := openapi3.NewLoader().LoadFromData([]byte(namesContract))
	if err != nil {
		t.Fatalf("loading the contract: %v", err)
	}
	tests := []struct {
		operation string
		want      string
	}{
		{operation: "jsonClash", want: "id"},
		{operation: "mergePatchClash", want: "id"},
		{operation: "queryClash", want: "id"},
		{operation: "namedApart", want: ""},
		{operation: "yamlBody", want: ""},
		{operation: "noBody", want: ""},
	}
	for _, test := range tests {
		t.Run(test.operation, func(t *testing.T) {
			t.Parallel()
			for _, item := range spec.Paths.Map() {
				for _, operation := range item.Operations() {
					if operation.OperationID != test.operation {
						continue
					}
					got, err := repeatedArgument(spec, slices.Concat(item.Parameters, operation.Parameters), operation.RequestBody)
					if err != nil || got != test.want {
						t.Errorf("repeatedArgument() = %q, %v; want %q, nil", got, err, test.want)
					}
					return
				}
			}
			t.Fatalf("the contract has no operation %s", test.operation)
		})
	}
}

// namesContract is TestRepeatedArgument's contract: an operation whose path ID shares a name with its JSON body's
// property, with its merge patch's, and with its own query parameter, and others that take every name once.
const namesContract = `
openapi: 3.1.0
info: {title: names, version: "1"}
paths:
  /things/{id}:
    parameters:
      - {name: id, in: path, required: true, schema: {type: string}}
    post:
      operationId: jsonClash
      requestBody:
        content:
          application/json:
            schema: {type: object, properties: {id: {type: string}, title: {type: string}}}
      responses: {"204": {description: done}}
    patch:
      operationId: mergePatchClash
      requestBody:
        content:
          application/merge-patch+json:
            schema: {type: object, properties: {id: {type: string}}}
      responses: {"204": {description: done}}
    get:
      operationId: queryClash
      parameters:
        - {name: id, in: query, schema: {type: string}}
      responses: {"204": {description: done}}
  /others/{otherID}:
    parameters:
      - {name: otherID, in: path, required: true, schema: {type: string}}
    post:
      operationId: namedApart
      requestBody:
        content:
          application/json:
            schema: {type: object, properties: {id: {type: string}}}
      responses: {"204": {description: done}}
    put:
      operationId: yamlBody
      requestBody:
        content:
          application/yaml:
            schema: {type: string}
      responses: {"204": {description: done}}
    get:
      operationId: noBody
      responses: {"204": {description: done}}
`
