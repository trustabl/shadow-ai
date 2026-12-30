package report

import (
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/schema"
)

// orgOf is the company's domain, read from the address of who ran the command. It is
// "" when runBy is no address, and for an address that names no company: one at a
// mail provider that anyone can sign up with, or a no-reply address of a code host.
func orgOf(runBy string) string {
	if !schema.ValidPerson(runBy) {
		return ""
	}
	_, domain, _ := strings.Cut(strings.ToLower(runBy), "@")
	labels := strings.Split(domain, ".")
	if publicMail[domain] || publicMailNames[labels[0]] && countryEnd(labels[1:]) ||
		slices.Contains(labels, "noreply") || slices.Contains(labels, "no-reply") {
		return ""
	}
	return domain
}

// countryEnd reports whether labels are what a mail provider's name ends in: com, fr
// or co.uk, but not acme.com or cloud.
func countryEnd(labels []string) bool {
	switch len(labels) {
	case 1:
		return labels[0] == "com" || labels[0] == "net" || len(labels[0]) == 2
	case 2:
		return (labels[0] == "co" || labels[0] == "com") && len(labels[1]) == 2
	}
	return false
}

// publicMailNames are the mail providers with a domain for each country.
var publicMailNames = setOf("gmx hotmail live outlook yahoo yandex")

// publicMail are the domains of other mail providers that anyone can sign up with, and
// of internet providers that give their customers an address.
var publicMail = setOf("gmail.com googlemail.com msn.com passport.com rocketmail.com ymail.com aol.com " +
	"icloud.com mac.com me.com proton.me protonmail.com protonmail.ch pm.me tuta.com tuta.io tutamail.com " +
	"tutanota.com tutanota.de fastmail.com fastmail.fm hey.com hushmail.com mail.com email.com mailbox.org " +
	"posteo.de posteo.net disroot.org riseup.net zoho.com zohomail.com zohomail.eu zohomail.in duck.com " +
	"web.de freenet.de t-online.de arcor.de orange.fr wanadoo.fr free.fr laposte.net sfr.fr libero.it " +
	"virgilio.it tiscali.it seznam.cz wp.pl o2.pl onet.pl interia.pl ukr.net mail.ru bk.ru inbox.ru list.ru ya.ru " +
	"rambler.ru qq.com foxmail.com 163.com 126.com yeah.net sina.com sina.cn sohu.com aliyun.com naver.com " +
	"hanmail.net daum.net kakao.com nate.com rediffmail.com uol.com.br bol.com.br terra.com.br " +
	"comcast.net verizon.net att.net sbcglobal.net bellsouth.net cox.net charter.net btinternet.com " +
	"virginmedia.com sky.com talktalk.net bigpond.com optusnet.com.au shaw.ca rogers.com telus.net")

func setOf(words string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(words) {
		set[w] = true
	}
	return set
}
