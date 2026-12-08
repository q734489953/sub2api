package service

// hx patch: where the admin 更新 button looks for releases.
//
// The fork's "hx follow upstream" workflow rebuilds every upstream
// Wei-Shaw/sub2api release with the hx patches and publishes it under the
// same version, so updating from the admin page keeps the patches.
// Upstream has `githubRepo = "Wei-Shaw/sub2api"` in update_service.go.
var githubRepo = "q734489953/sub2api"
