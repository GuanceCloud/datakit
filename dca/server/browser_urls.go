// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

func validateBrowserURLs(opt *ServerOptions) error {
	var login, docs string
	if opt != nil {
		login, docs = opt.LoginURL, opt.DocURL
	}
	for _, item := range []struct {
		name, value string
		document    bool
	}{{"DCA_LOGIN_URL", login, false}, {"DCA_DOC_URL", docs, true}} {
		if item.value == "" {
			continue
		}
		u, err := url.Parse(item.value)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil ||
			(item.document && (u.RawQuery != "" || u.Fragment != "")) {
			return fmt.Errorf("%s must be an absolute HTTP(S) URL without credentials; DCA_DOC_URL cannot contain a query or fragment", item.name)
		}
	}
	return nil
}

func documentRedirectHandler(docURL string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var base string
		switch c.Param("brand") {
		case "guance":
			base = "https://docs.guance.com"
		case "truewatch":
			base = "https://docs.truewatch.com"
		default:
			c.Status(http.StatusNotFound)
			return
		}
		if docURL != "" {
			base = strings.TrimRight(docURL, "/")
		}
		u, err := url.Parse(base)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.Redirect(http.StatusTemporaryRedirect, u.JoinPath(c.Param("path")).String())
	}
}

func browserLoginHandler(destination string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if destination == "" {
			consoleRedirectHandler(c)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.Redirect(http.StatusTemporaryRedirect, destination)
	}
}
