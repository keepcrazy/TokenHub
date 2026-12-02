package server

import (
	"strings"
	"testing"
)

func TestDirectoryIdentifiersUseIndependentCollisionDomains(t *testing.T) {
	identifiers := assignDirectoryIdentifiers(
		directoryIdentity{Username: "liuyong", EmailLocal: "ly"},
		"Suijin.com",
		[]string{"luoying", "linyuan"},
		[]string{"ly", "ly1"},
	)
	if identifiers.Username != "liuyong" || identifiers.Email != "ly2@suijin.com" {
		t.Fatalf("identifiers = %+v", identifiers)
	}
}

func TestNextUniqueIdentifierUsesFirstAvailablePositiveSuffix(t *testing.T) {
	for _, tc := range []struct {
		base string
		used []string
		want string
	}{
		{base: "zhangsan", used: nil, want: "zhangsan"},
		{base: "zhangsan", used: []string{"zhangsan"}, want: "zhangsan1"},
		{base: "zhangsan", used: []string{"zhangsan", "zhangsan1", "zhangsan3"}, want: "zhangsan4"},
		{base: "zhangsan", used: []string{"zhangsan1", "zhangsan3"}, want: "zhangsan4"},
	} {
		if got := nextUniqueIdentifier(tc.base, tc.used); got != tc.want {
			t.Errorf("nextUniqueIdentifier(%q, %v) = %q, want %q", tc.base, tc.used, got, tc.want)
		}
	}
}

func TestDirectoryPinyinCollisionExample(t *testing.T) {
	names := []string{"罗颖", "刘泳", "林媛"}
	usedUsernames := []string{}
	usedEmailLocals := []string{}
	var got []directoryIdentifier
	for _, name := range names {
		identity := directoryIdentityForName(name, "", "union")
		assigned := assignDirectoryIdentifiers(identity, "suijin.com", usedUsernames, usedEmailLocals)
		usedUsernames = append(usedUsernames, assigned.Username)
		usedEmailLocals = append(usedEmailLocals, assigned.Email[:strings.IndexByte(assigned.Email, '@')])
		got = append(got, assigned)
	}
	for i, want := range []directoryIdentifier{
		{Username: "luoying", Email: "ly@suijin.com"},
		{Username: "liuyong", Email: "ly1@suijin.com"},
		{Username: "linyuan", Email: "ly2@suijin.com"},
	} {
		if got[i] != want {
			t.Errorf("identity[%d] = %+v, want %+v", i, got[i], want)
		}
	}
}
