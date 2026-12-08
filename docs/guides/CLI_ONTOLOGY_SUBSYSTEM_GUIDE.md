# CLI Ontology Subsystem Guide (`zqk ontology`)

The `zqk ontology` command imports external semantic ontologies (RDF/OWL, Turtle, RDF/XML, JSON-LD, Cypher) and translates them into the Knowledge Kernel domain ontology.

## Command Synopsis

```bash
zqk ontology <subcommand> [flags]
```

### Subcommands

| Subcommand | Description |
| --- | --- |
| `import` | Import an ontology from a local file with automatic or explicit format detection. |

## Subcommand Reference

### `zqk ontology import`

Detects the ontology serialization format, validates the source document, and translates concepts and relations into the kernel domain ontology.

```bash
# Import an RDF/OWL file (auto-detect format)
zqk ontology import --file organizational.owl

# Import a Turtle file with explicit input format
zqk ontology import --file schema.ttl --input-format rdf_owl

# Structured JSON or YAML output
zqk ontology import --file organizational.owl -f json
zqk ontology import --file organizational.owl -f yaml
```

| Flag | Default | Description |
| --- | --- | --- |
| `--file <path>` | `""` | Path to the ontology file to import. |
| `--input-format <fmt>` | auto-detect | Input serialization format (`rdf_owl`, `turtle`, `cypher`, etc.). |

## See Also

- [CLI Domain Subsystem and Ontology Registration Guide](./CLI_DOMAIN_SUBSYSTEM_AND_ONTOLOGY_REGISTRATION_GUIDE.md)
- [CLI Semantic Subsystem Guide](./CLI_SEMANTIC_SUBSYSTEM_GUIDE.md)
- [CLI Command Taxonomy and Operations Guide](./CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md)
