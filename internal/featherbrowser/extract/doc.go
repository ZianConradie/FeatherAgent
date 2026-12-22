// Package extract implements FeatherBrowser's extraction and document
// conversion capability (Milestone 3).
//
// The pipeline is explicitly staged: fetch -> parse -> clean -> extract ->
// normalize -> optimize -> render/return. Each stage has a small interface so
// it can be tested and replaced independently. Extraction is deterministic and
// model-independent: it never paraphrases source wording, keeps provenance and
// bounds output by Unicode code points (never model-specific tokens).
package extract
