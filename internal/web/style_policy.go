package web

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"html/template"
	"strings"
)

// interfaceStyleHash is the Content-Security-Policy source for the console
// stylesheet: the sha256 of the text inside the one <style> element that
// "interface-styles" renders. It is taken from the rendered template, not the
// file, because html/template drops CSS comments. Console templates carry no
// style attributes and no other <style> element, so the Hub allows this hash
// instead of 'unsafe-inline'.
var interfaceStyleHash = mustInterfaceStyleHash()

// InterfaceStyleHash returns the sha256- source value, without quotes, of the
// stylesheet every console and account page embeds.
func InterfaceStyleHash() string { return interfaceStyleHash }

func mustInterfaceStyleHash() string {
	t := template.Must(template.New("").ParseFS(templateFS, "templates/styles.html"))
	var out strings.Builder
	if err := t.ExecuteTemplate(&out, "interface-styles", nil); err != nil {
		panic(err)
	}
	css, err := onlyStyleElement(out.String())
	if err != nil {
		panic(fmt.Sprintf("interface-styles: %v", err))
	}
	sum := sha256.Sum256([]byte(css))
	return "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
}

// onlyStyleElement returns the text of the single <style> element in s.
func onlyStyleElement(s string) (string, error) {
	const open, close = "<style>", "</style>"
	start, end := strings.Index(s, open), strings.Index(s, close)
	if start < 0 || end < start || strings.Count(s, "<style") != 1 {
		return "", fmt.Errorf("want exactly one %s element", open)
	}
	return s[start+len(open) : end], nil
}
