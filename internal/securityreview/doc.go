// Package securityreview holds the TESTS of the security review of the platform's public surfaces (Phase 8, chunk B4; the review itself is Docs/security-review.md). It has no code of its own: every file
// here is a test that reads the platform's own tables (the routers, the limiter's classes, the Go sources) and holds a claim of the review to them, so that the document cannot drift from what the
// service does:
//
//   - inventory_test.go   the inventory of public routes in the review is the union of the routers' tables, row for row, and each row says what the rate limit and the header class of the code are;
//   - findings_test.go    every finding is a well-formed row, every FIXED row names a test that exists, every ACCEPTED row says why and whose it is;
//   - headers_test.go     every class of response of the whole service carries every security header with its exact value (with one control per header: a handler without the middleware fails each);
//   - sqlbuild_test.go    no SQL is built from a string a caller chose: every place Go code builds SQL by Sprintf or concatenation is listed, with its reason;
//   - csvwriter_test.go   nothing writes a CSV except through internal/csvsafe (the formula-injection wall).
//
// WHAT THESE DO NOT CHECK is printed by each test and in the review's last section.
package securityreview
