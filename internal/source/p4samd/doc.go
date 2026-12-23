// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

// Package p4samd provides a source implementation that integrates with Mia-Care P4SaMD, the
// platform that holds the regulated lifecycle of software as a medical device. It syncs the
// products a service account can read: their requirements, risks, control measures, test cases,
// software items, vulnerability findings, SBOMs and documents, and the trace links between them.
// Its webhook reads again what the P4SaMD events say has changed.
//
// P4SaMD stays the system of record. The source reads identifiers, titles, states and
// classifications; the long regulated texts, such as descriptions, hazards and test steps, and the
// names of people are never decoded, so no mapping can write them.
package p4samd
