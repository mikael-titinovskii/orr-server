import { describe, expect, it } from "vitest";

import { modelOptions, stopwatchScope } from "./session";

describe("stopwatchScope", () => {
  it("separates the user, the key and the model", () => {
    const base = stopwatchScope("mike@example.com", "key1", "a/one");
    expect(base).not.toBe(stopwatchScope("sam@example.com", "key1", "a/one"));
    expect(base).not.toBe(stopwatchScope("mike@example.com", "key2", "a/one"));
    expect(base).not.toBe(stopwatchScope("mike@example.com", "key1", "b/two"));
    expect(base).not.toBe(stopwatchScope("mike@example.com", "key1", ""));
  });
});

describe("modelOptions", () => {
  it("lists the log's models once each, sorted", () => {
    expect(modelOptions(["b/two", "a/one", "a/one"], "")).toEqual(["a/one", "b/two"]);
  });

  it("keeps the selected model even when the log no longer holds it", () => {
    expect(modelOptions(["a/one"], "c/three")).toEqual(["a/one", "c/three"]);
  });

  it("is empty when nothing has been requested", () => {
    expect(modelOptions([], "")).toEqual([]);
  });
});
