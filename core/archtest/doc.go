// Package archtest carries no production code. It only holds the test that
// enforces the layering of core/ — by rule, not by convention: the compiler
// catches import cycles, this test catches an edge that points the wrong way
// (a kit reaching into a runtime helper, a runtime package importing a worker).
package archtest
