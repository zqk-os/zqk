// Package vendorregistry provides the unified, thread-safe leaf registry of
// canonical agent and host vendor identifiers, alias normalization, model-tier
// alias mappings, adapter vendor mappings, prompt profile and usage-ingest
// capability flags, and workspace/environment detection markers.
//
// It depends solely on the Go standard library so higher-level packages
// (agentdelivery, agentprompt, swarm, agentonboard, etc.) can share a single
// source of truth without introducing import cycles.
package vendorregistry
