package admission

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/opendatahub-io/ai-metering-service/internal/api"
)

type AdmissionKeys struct {
	User         string
	Groups       []string
	Organization string
	Tenant       string
}

func ResourceHash(resource map[string]string) string {
	keys := slices.Sorted(maps.Keys(resource))
	parts := make([]string, len(keys))
	for i, key := range keys {
		parts[i] = escape(key) + "=" + escape(resource[key])
	}
	seq := strings.Join(parts, "|")
	hash := sha256.Sum256([]byte(seq))
	return hex.EncodeToString(hash[:8])
}

var escaper = strings.NewReplacer(`\`, `\\`, `=`, `\=`, `|`, `\|`)

func escape(s string) string {
	return escaper.Replace(s)
}

func BuildBalanceKey(tenantID, budgetID string) string {
	return fmt.Sprintf("ai-metering:%s:balance:%s", tenantID, budgetID)
}

func BuildReverseMapEntry(tenantID string, resource map[string]string) (key string, value string, err error) {
	jsonResource, err := json.Marshal(resource)
	if err != nil {
		return "", "", err
	}
	key = fmt.Sprintf("ai-metering:%s:resource:%s", tenantID, ResourceHash(resource))
	value = string(jsonResource)
	return key, value, nil
}

// qualifyGroupName qualifies a group name with the organization when one is
// present, so two organizations under the same tenant that define a group
// with the same name do not share a flag. Without an organization the name
// is used as-is (vanilla RHOAI without AI Grid organizations). A name that
// already contains a "/" is already qualified (an org-scoped policy subject)
// and is returned as-is.
func qualifyGroupName(name, organization string) string {
	if strings.Contains(name, "/") {
		return name
	}
	if organization != "" {
		return organization + "/" + name
	}
	return name
}

// BuildAdmissionKey builds the admission flag key for one (subject, resource)
// pair. The organization qualifies group names so identically named groups
// in different organizations get distinct flags (see ADR § Group and
// Organization Scoping). Pass the identity's organization; empty when none.
func BuildAdmissionKey(tenantID string, subject api.Subject, resource map[string]string, organization string) string {
	name := subject.Name
	if subject.Kind == api.SubjectKindGroup {
		name = qualifyGroupName(name, organization)
	}
	return fmt.Sprintf("ai-metering:%s:admit:%s:%s:%s",
		tenantID, subject.Kind, name, ResourceHash(resource))
}

func BuildAdmissionKeys(tenantID string, identity api.Identity, resource map[string]string) AdmissionKeys {
	hash := ResourceHash(resource)

	keys := AdmissionKeys{
		Tenant: fmt.Sprintf("ai-metering:%s:admit:tenant:%s:%s", tenantID, tenantID, hash),
	}

	if identity.User != "" {
		keys.User = fmt.Sprintf("ai-metering:%s:admit:user:%s:%s", tenantID, identity.User, hash)
	}

	for _, group := range identity.Groups {
		name := qualifyGroupName(group, identity.Organization)
		keys.Groups = append(keys.Groups, fmt.Sprintf("ai-metering:%s:admit:group:%s:%s", tenantID, name, hash))
	}

	if identity.Organization != "" {
		keys.Organization = fmt.Sprintf("ai-metering:%s:admit:organization:%s:%s", tenantID, identity.Organization, hash)
	}

	return keys
}
