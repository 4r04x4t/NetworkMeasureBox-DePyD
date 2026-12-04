//go:build !router

package terms_test

import area "nmb/internal/web/api/terms"

func (b *bed) rtrDeps() area.RTRDeps { return area.RTRDeps{} }
