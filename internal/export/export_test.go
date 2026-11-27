// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package export

import (
	"os"
	T "testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/changes"
)

func TestRenderBuf(t *T.T) {
	t.Run(`basic`, func(t *T.T) {
		md := []byte(`
{{ InstallCmd 4 (.WithPlatform "windows") }}
			`)

		p := &Params{}
		x, err := p.renderBuf(md)
		assert.NoError(t, err)
		t.Logf("\n%s", x)
	})

	t.Run(`multiline`, func(t *T.T) {
		md := []byte(`
{{ InstallCmd 4
(.WithPlatform "windows")
(.WithVersion "-1.2.3")
}}
			`)

		p := &Params{}
		x, err := p.renderBuf(md)
		assert.NoError(t, err)
		t.Logf("\n%s", x)
	})

	t.Run(`multiline-without-indent`, func(t *T.T) {
		md := []byte(`
{{ InstallCmd 0
(.WithPlatform "windows")
(.WithVersion "-1.2.3")
}}
			`)

		p := &Params{}
		x, err := p.renderBuf(md)
		assert.NoError(t, err)
		t.Logf("\n%s", x)
	})

	t.Run(`render-ui-steps`, func(t *T.T) {
		md := []byte(`{{ UISteps "1,2,3" ","}}`)

		p := &Params{}
		x, err := p.renderBuf(md)
		assert.NoError(t, err)
		assert.Equal(t, "**1** ➔ **2** ➔ **3**", string(x))
		t.Logf("%s", x)

		md = []byte(`{{ UISteps "   1,2   ,3   " "," }}`)

		x, err = p.renderBuf(md)
		assert.NoError(t, err)
		assert.Equal(t, "**1** ➔ **2** ➔ **3**", string(x))
		t.Logf("%s", x)
	})

	t.Run("ChangeManifests", func(t *T.T) {
		p := &Params{
			ChangeManifests: changes.MustLoadAllManifest(),
		}

		assert.NotNil(t, p.ChangeManifests)

		t.Logf("%+#v", p.ChangeManifests)

		md := []byte(`{{ if eq .ChangeManifests.K8sManifest nil }}
{{ else }}
## Kubernetes {#k8s}

当前版本： {{  .ChangeManifests.K8sManifest.Version }}

{{.ChangeManifests.K8sManifest.MDTable "zh" }}

{{ end }}

{{ if eq .ChangeManifests.HostManifest nil }}
{{ else }}
## 主机 {#host}

当前版本： {{  .ChangeManifests.HostManifest.Version }}

{{.ChangeManifests.HostManifest.MDTable "zh" }}

{{ end }}
		`)

		x, err := p.renderBuf(md)
		assert.NoError(t, err)
		t.Logf("%s", x)
	})
}

func TestOfflineBundleDownloadLinks(t *T.T) {
	for _, lang := range []string{"zh", "en"} {
		md, err := os.ReadFile("doc/" + lang + "/datakit-offline-install.md")
		require.NoError(t, err)
		for _, version := range []string{"1.94.5", "2.16.1", "2.17.0", "2.19.2", "2.20.0"} {
			rendered, err := (&Params{Version: version}).renderBuf(md)
			require.NoError(t, err)
			switch version {
			case "1.94.5":
				assert.Contains(t, string(rendered), "/datakit/installer-linux-amd64-1.94.5)")
				assert.Contains(t, string(rendered), ",dk_upgrader-windows-amd64.tar.gz,data.tar.gz")
				assert.Contains(t, string(rendered), "/datakit/datakit-apm-inject-linux-amd64-1.94.5.tar.gz)")
			case "2.16.1", "2.17.0":
				suffix := ".tar.gz"
				if version == "2.17.0" {
					suffix = "-2.17.0.tar.gz"
				}
				for _, platform := range []string{"linux-amd64", "windows-amd64"} {
					assert.Contains(t, string(rendered), ",dk_upgrader-"+platform+suffix+",data.tar.gz", "%s %s %s", lang, version, platform)
				}
			case "2.19.2":
				assert.Contains(t, string(rendered), "/datakit-v2/installer-linux-amd64-2.19.2)")
				assert.NotContains(t, string(rendered), "-offline-windows-amd64-")
				assert.Contains(t, string(rendered), "--download-only")
			case "2.20.0":
				assert.Contains(t, string(rendered), "datakit-offline-windows-amd64-2.20.0.zip")
			}
		}
	}
}
