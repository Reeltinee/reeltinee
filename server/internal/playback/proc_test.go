package playback

import (
	"slices"
	"testing"

	"github.com/reeltinee/reeltinee/internal/mediaenv"
)

// FFmpeg gets the server's environment without Reeltinee's settings or any
// variable named as a secret; what the GPU and the system need passes.
func TestChildEnv(t *testing.T) {
	got := mediaenv.Child([]string{
		"PATH=/usr/bin", "HOME=/data", "TZ=UTC", "NVIDIA_DRIVER_CAPABILITIES=all", "LIBVA_DRIVER_NAME=iHD",
		"CUDA_CACHE_PATH=/data/cuda", "VK_ICD_FILENAMES=/etc/vulkan/icd.d/nvidia.json",
		"REELTINEE_OIDC_CLIENT_SECRET=s", "REELTINEE_ADMIN_PASSWORD=p", "REELTINEE_BASE_URL=https://tv",
		"REELTINEE_AGENT_TOKENS=t", "ASSISTANT_TOKEN=t", "AIOSTREAMS_MANIFEST_URL=https://u:p@x", "MDBLIST_API_KEY=k",
		"DB_PASSWD=p", "SOME_PRIVATE_KEY=k", "ODD", // no "=": kept as it is
	})
	want := []string{"PATH=/usr/bin", "HOME=/data", "TZ=UTC", "NVIDIA_DRIVER_CAPABILITIES=all", "LIBVA_DRIVER_NAME=iHD",
		"CUDA_CACHE_PATH=/data/cuda", "VK_ICD_FILENAMES=/etc/vulkan/icd.d/nvidia.json", "ODD"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}
