// Package consumer owns event consumers and their places in the event log.
// It owns the event_consumer table, whose statements are in queries.sql.
//
// A Dispatcher, which wispd runs, hands each Consumer the events after its
// place, in seq order. A Handle consumer handles each event in a BEGIN
// IMMEDIATE transaction that also moves its place, so its writes and its
// place commit or roll back together. A Deliver consumer does its work
// outside the store, with no transaction open, and its place moves after,
// so it may see an event again (at least once). A consumer first seen
// starts at the end of the log (PlaceNew), so history isn't replayed into
// it. One that fails is tried again after 1 s, 5 s, then every 30 s, logs
// each new error once, keeps its failure in event_consumer until it moves
// on, and blocks only itself. Failing lists the failing ones for wisp
// doctor. Passed is the place every named consumer has passed, which
// wispd's events chore prunes up to. AfterHandled sets a function the
// Dispatcher calls after each pass in which any consumer was handed an
// event, outside the pass's lock: wispd pokes its task watch with it, so
// what a consumer wrote, such as a failed setup's window needing you,
// reaches the task watch without a wake.
package consumer
