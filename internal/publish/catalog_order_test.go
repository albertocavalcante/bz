package publish

import (
	"testing"

	"github.com/albertocavalcante/go-bzlmod-ast/bazelversion"
	"github.com/stretchr/testify/require"
)

func TestCatalogOrder(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"1.01", "1.1", 0}, {"1.01.1", "1.1.0", 1}, {"1.9", "1.10", -1},
		{"1.2-rc.1", "1.2", -1}, {"1.2-rc.10", "1.2-rc.2", 1}, {"1.2.0", "1.2.a", -1},
	} {
		a, err := bazelversion.Parse(tc.a)
		require.NoError(t, err)
		b, err := bazelversion.Parse(tc.b)
		require.NoError(t, err)
		require.Equal(t, tc.want, compareBCR(a, b), "%s vs %s", tc.a, tc.b)
		require.Equal(t, -tc.want, compareBCR(b, a), "%s vs %s", tc.b, tc.a)
	}
}

func TestBackportOrder(t *testing.T) {
	doc, err := parseCatalog([]byte(`{"versions":["1.1.0","2"]}`))
	require.NoError(t, err)
	for _, tc := range []struct {
		order VersionOrder
		want  string
	}{
		{BazelOrder, `{"versions":["1.01.1","1.1.0","2"]}`},
		{BCROrder, `{"versions":["1.1.0","1.01.1","2"]}`},
	} {
		got, err := doc.insert("1.01.1", tc.order)
		require.NoError(t, err)
		require.Equal(t, tc.want, string(got))
	}
	_, err = doc.insert("1.3", "")
	require.EqualError(t, err, "choose Bazel or BCR version order")
	_, err = insertionIndex([]string{"1.1.0"}, "1.01.1", BCROrder)
	require.EqualError(t, err, "latest version differs: BCR selects 1.01.1, Bazel selects 1.1.0")
}
