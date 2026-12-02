package server

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/mozillazg/go-pinyin"
)

type directoryIdentity struct {
	FullPinyin string
	Initials   string
	Username   string
	Password   string
	EmailLocal string
}

type directoryIdentifier struct {
	Username string
	Email    string
}

var asciiIdentityPattern = regexp.MustCompile(`[^a-z0-9]+`)

func directoryIdentityForName(name, employeeNo, unionID string) directoryIdentity {
	full, initials := directoryPinyin(name)
	username := full
	if username == "" {
		username = asciiIdentityPattern.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "")
	}
	if username == "" {
		username = "user" + asciiIdentityPattern.ReplaceAllString(strings.ToLower(strings.TrimSpace(employeeNo)), "")
	}
	if username == "user" {
		fallback := strings.TrimSpace(unionID)
		if len(fallback) > 6 {
			fallback = fallback[len(fallback)-6:]
		}
		username += fallback
	}
	password := initials
	if password != "" {
		password = strings.ToUpper(password[:1]) + password[1:] + "@123"
	}
	return directoryIdentity{FullPinyin: full, Initials: initials, Username: username, Password: password, EmailLocal: initials}
}

func directoryPinyin(name string) (string, string) {
	var han strings.Builder
	for _, r := range name {
		if unicode.Is(unicode.Han, r) {
			han.WriteRune(r)
		}
	}
	if han.Len() == 0 {
		return "", ""
	}
	args := pinyin.NewArgs()
	args.Style = pinyin.Normal
	syllables := pinyin.LazyConvert(han.String(), &args)
	full := strings.ToLower(strings.Join(syllables, ""))
	var initials strings.Builder
	for _, syllable := range syllables {
		if syllable != "" {
			initials.WriteString(strings.ToLower(syllable[:1]))
		}
	}
	return full, initials.String()
}

func assignDirectoryIdentifiers(identity directoryIdentity, emailDomain string, usedUsernames, usedEmails []string) directoryIdentifier {
	return directoryIdentifier{
		Username: nextUniqueIdentifier(identity.Username, usedUsernames),
		Email:    nextUniqueIdentifier(identity.EmailLocal, usedEmails) + "@" + strings.ToLower(strings.TrimSpace(emailDomain)),
	}
}

func nextUniqueIdentifier(base string, used []string) string {
	maxSuffix := 0
	collision := false
	for _, value := range used {
		if !strings.HasPrefix(value, base) {
			continue
		}
		suffix := strings.TrimPrefix(value, base)
		if suffix == "" {
			collision = true
			continue
		}
		number, err := strconv.Atoi(suffix)
		if err == nil && number > 0 {
			collision = true
			if number > maxSuffix {
				maxSuffix = number
			}
		}
	}
	if !collision {
		return base
	}
	return base + strconv.Itoa(maxSuffix+1)
}

func containsExact(values []string, wanted string) bool {
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), wanted) {
			return true
		}
	}
	return false
}
