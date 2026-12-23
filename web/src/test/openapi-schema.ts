import { readFileSync } from "node:fs";
import { resolve } from "node:path";

/** The subset of an OpenAPI 3.0 schema object the API document uses. */
export interface OpenAPISchema {
  $ref?: string;
  type?: "object" | "array" | "string" | "integer" | "number" | "boolean";
  format?: string;
  nullable?: boolean;
  enum?: unknown[];
  properties?: Record<string, OpenAPISchema>;
  required?: string[];
  items?: OpenAPISchema;
  additionalProperties?: boolean | OpenAPISchema;
  minimum?: number;
  maximum?: number;
  readOnly?: boolean;
}

interface OpenAPIDocument {
  components: { schemas: Record<string, OpenAPISchema> };
}

/** The served API document, read from the Go handler package. */
export function loadOpenAPI(): OpenAPIDocument {
  const path = resolve(__dirname, "../../../internal/handler/docs/openapi.json");
  return JSON.parse(readFileSync(path, "utf8")) as OpenAPIDocument;
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

/**
 * Validates a request body against a component schema and returns the
 * problems found (empty when valid). Stricter than JSON Schema's defaults in
 * one deliberate way: a property the schema does not list is an error,
 * because the server's decoder silently drops it and the change the user
 * made is lost. readOnly properties may not be sent.
 */
export function validateBody(doc: OpenAPIDocument, schemaName: string, value: unknown): string[] {
  const errors: string[] = [];
  const resolveRef = (s: OpenAPISchema): OpenAPISchema => {
    let cur = s;
    while (cur.$ref) {
      const name = cur.$ref.replace("#/components/schemas/", "");
      const next = doc.components.schemas[name];
      if (!next) throw new Error(`unresolved $ref ${cur.$ref}`);
      cur = next;
    }
    return cur;
  };

  const check = (path: string, raw: OpenAPISchema, v: unknown): void => {
    const s = resolveRef(raw);
    if (v === null) {
      if (!s.nullable) errors.push(`${path}: null is not allowed`);
      return;
    }
    if (s.enum && !s.enum.includes(v)) {
      errors.push(`${path}: ${JSON.stringify(v)} is not one of ${JSON.stringify(s.enum)}`);
    }
    switch (s.type) {
      case "string":
        if (typeof v !== "string") errors.push(`${path}: expected a string, got ${typeof v}`);
        else if (s.format === "uuid" && !UUID.test(v)) errors.push(`${path}: ${JSON.stringify(v)} is not a UUID`);
        return;
      case "boolean":
        if (typeof v !== "boolean") errors.push(`${path}: expected a boolean, got ${typeof v}`);
        return;
      case "integer":
      case "number":
        if (typeof v !== "number" || (s.type === "integer" && !Number.isInteger(v))) {
          errors.push(`${path}: expected ${s.type === "integer" ? "an integer" : "a number"}, got ${JSON.stringify(v)}`);
          return;
        }
        if (s.minimum !== undefined && v < s.minimum) errors.push(`${path}: ${v} is below ${s.minimum}`);
        if (s.maximum !== undefined && v > s.maximum) errors.push(`${path}: ${v} is above ${s.maximum}`);
        return;
      case "array":
        if (!Array.isArray(v)) {
          errors.push(`${path}: expected an array`);
          return;
        }
        v.forEach((item, i) => check(`${path}[${i}]`, s.items ?? {}, item));
        return;
      case "object": {
        if (typeof v !== "object" || Array.isArray(v)) {
          errors.push(`${path}: expected an object`);
          return;
        }
        const obj = v as Record<string, unknown>;
        for (const key of s.required ?? []) {
          if (!(key in obj)) errors.push(`${path}: missing required ${key}`);
        }
        for (const [key, val] of Object.entries(obj)) {
          if (val === undefined) continue; // dropped by JSON.stringify
          const prop = s.properties?.[key];
          if (!prop) {
            if (typeof s.additionalProperties === "object") check(`${path}.${key}`, s.additionalProperties, val);
            else errors.push(`${path}: ${key} is not a documented property (the server ignores it)`);
            continue;
          }
          if (resolveRef(prop).readOnly) errors.push(`${path}.${key}: read-only`);
          check(`${path}.${key}`, prop, val);
        }
        return;
      }
      default:
        return; // untyped: anything goes
    }
  };

  const root = doc.components.schemas[schemaName];
  if (!root) return [`components.schemas.${schemaName} does not exist`];
  // Round-trip through JSON so the check sees exactly what is sent.
  check(schemaName, root, JSON.parse(JSON.stringify(value)));
  return errors;
}

interface OpenAPIParameter {
  $ref?: string;
  name?: string;
  in?: string;
  schema?: OpenAPISchema;
}

/** The query parameters an operation documents, with $refs resolved. */
export function queryParameters(doc: OpenAPIDocument, path: string, method = "get"): Map<string, OpenAPISchema | undefined> {
  const raw = doc as unknown as {
    paths: Record<string, Record<string, { parameters?: OpenAPIParameter[] }>>;
    components: { parameters?: Record<string, OpenAPIParameter> };
  };
  const out = new Map<string, OpenAPISchema | undefined>();
  for (const p of raw.paths[path]?.[method]?.parameters ?? []) {
    const param = p.$ref ? raw.components.parameters?.[p.$ref.split("/").pop() ?? ""] : p;
    if (param?.in === "query" && param.name) out.set(param.name, param.schema);
  }
  return out;
}
