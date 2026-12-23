/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

// Package privatelink holds the hub/member contract for AFD Private Link approval.
package privatelink

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

// ApprovalToken binds an AFD Private Link request to one exported member Service and PLS.
// The hub embeds it in the AFD origin request message; the member recomputes it from its
// own Service UID before approving. The member Service UID is known only to the member and
// hub readers, unlike AFD resource names, which are derivable from public hostnames.
func ApprovalToken(serviceUID, privateLinkResourceID string) string {
	hash := sha256.New()
	for _, part := range []string{"fleet-afd-pls-approval/v1", serviceUID, strings.ToLower(privateLinkResourceID)} {
		fmt.Fprintf(hash, "%d:%s", len(part), part)
	}
	return fmt.Sprintf("approval-%x", hash.Sum(nil)[:16])
}

// RequestMessage is the AFD origin request message carrying the approval token.
func RequestMessage(profileName, serviceUID, privateLinkResourceID string) string {
	return "Fleet AFD private origin for " + profileName + " " + ApprovalToken(serviceUID, privateLinkResourceID)
}
