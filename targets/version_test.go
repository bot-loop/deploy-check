package targets

import (
	"strings"
	"testing"
)

func TestVersion(t *testing.T) {
	digest := "sha256:" + strings.Repeat("0", 64)
	kustomize := Service{Extract: VersionRule{KustomizeImage: "img"}}
	values := Service{Extract: VersionRule{Pointer: "/image/tag", DigestPointer: "/image/digest"}}
	for name, tc := range map[string]struct {
		service Service
		file    string
		want    Version
		target  string // 비면 오류
	}{
		"kustomize": {kustomize, "images:\n- {name: other, newTag: v9}\n- {name: img, newTag: v2, digest: '" + digest + "'}\n",
			Version{"v2", digest}, "v2"},
		"kustomize_digest_only": {kustomize, "images:\n- {name: img, digest: '" + digest + "'}\n", Version{Digest: digest}, digest},
		"values":                {values, "image: {tag: \"1.10\"}\n", Version{Tag: "1.10"}, "1.10"},
		"values_digest_only":    {values, "image: {digest: '" + digest + "'}\n", Version{Digest: digest}, digest},
		"json":                  {values, `{"image":{"tag":"v2"}}`, Version{Tag: "v2"}, "v2"},
		"alias":                 {values, "base: &i {tag: v3}\nimage: *i\n", Version{Tag: "v3"}, "v3"},
		"sequence_pointer": {Service{Extract: VersionRule{Pointer: "/a~1b/1/c~0d"}}, "a/b: [{}, {'c~d': v4}]\n",
			Version{Tag: "v4"}, "v4"},
		"float_tag":       {values, "image: {tag: 1.10}\n", Version{}, ""},
		"octal_tag":       {values, "image: {tag: 0123456}\n", Version{}, ""},
		"null_tag":        {values, "image: {tag: null, digest: '" + digest + "'}\n", Version{}, ""},
		"mapping_tag":     {values, "image: {tag: {a: b}}\n", Version{}, ""},
		"bad_characters":  {values, "image: {tag: 'v2; rm'}\n", Version{}, ""},
		"long_tag":        {values, "image: {tag: " + strings.Repeat("a", 129) + "}\n", Version{}, ""},
		"bad_digest":      {values, "image: {tag: v2, digest: 'sha256:abc'}\n", Version{}, ""},
		"neither":         {values, "image: {}\n", Version{}, ""},
		"bad_index":       {Service{Extract: VersionRule{Pointer: "/a/01"}}, "a: [v1, v2]\n", Version{}, ""},
		"duplicate_key":   {values, "image: {tag: v1, tag: v2}\n", Version{}, ""},
		"duplicate_image": {kustomize, "images:\n- {name: img, newTag: v1}\n- {name: img, newTag: v2}\n", Version{}, ""},
		"missing_image":   {kustomize, "images:\n- {name: other, newTag: v1}\n", Version{}, ""},
		"two_documents":   {values, "image: {tag: v1}\n---\nimage: {tag: v2}\n", Version{}, ""},
		"empty":           {values, "", Version{}, ""},
		"broken":          {values, "image: [\n", Version{}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := tc.service.Version([]byte(tc.file))
			if tc.target == "" {
				if err == nil {
					t.Errorf("version = %+v, want error", got)
				}
				return
			}
			if err != nil || got != tc.want || got.Target() != tc.target {
				t.Errorf("version = %+v, err = %v", got, err)
			}
		})
	}
}
