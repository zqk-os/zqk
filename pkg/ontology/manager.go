package ontology

import (
	"maps"
	"sync"
)

// OntologyManager defines the core interface for the Ontology Versioning Layer.
type OntologyManager interface {
	Register(o Ontology) error
	ResolveClass(name string) (Class, error)
	ValidateInstance(class string, properties map[string]any) error
}

type defaultManager struct {
	mu         sync.RWMutex
	ontologies map[string]Ontology
	classCache map[string]Class
}

// NewManager creates a new Ontology Manager.
func NewManager() OntologyManager {
	return &defaultManager{
		ontologies: make(map[string]Ontology),
		classCache: make(map[string]Class),
	}
}

func cloneClass(c Class) Class {
	if c.Properties != nil {
		c.Properties = maps.Clone(c.Properties)
	}
	return c
}

func cloneOntology(o Ontology) Ontology {
	if o.Classes != nil {
		cloned := make(map[string]Class, len(o.Classes))
		for name, class := range o.Classes {
			cloned[name] = cloneClass(class)
		}
		o.Classes = cloned
	}
	return o
}

func (m *defaultManager) Register(o Ontology) error {
	cloned := cloneOntology(o)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ontologies == nil {
		m.ontologies = make(map[string]Ontology)
	}
	if m.classCache == nil {
		m.classCache = make(map[string]Class)
	}
	m.ontologies[cloned.ID] = cloned
	for name, class := range cloned.Classes {
		m.classCache[name] = cloneClass(class)
	}
	return nil
}

func (m *defaultManager) ResolveClass(name string) (Class, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if c, ok := m.classCache[name]; ok {
		return cloneClass(c), nil
	}
	return Class{}, ErrClassNotFound
}

func (m *defaultManager) ValidateInstance(className string, properties map[string]any) error {
	class, err := m.ResolveClass(className)
	if err != nil {
		return err
	}
	for propName, prop := range class.Properties {
		if prop.Required {
			if _, exists := properties[propName]; !exists {
				return ErrInvalidInstance
			}
		}
	}
	return nil
}
