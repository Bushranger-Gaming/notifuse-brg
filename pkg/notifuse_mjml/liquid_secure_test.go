package notifuse_mjml

import (
	"strings"
	"testing"
	"time"
)

func TestSecureLiquidEngine_TimeoutEnforcement(t *testing.T) {
	t.Run("infinite loop causes timeout", func(t *testing.T) {
		renderAnInfiniteLoop(t)
	})

	t.Run("fast template completes before timeout", func(t *testing.T) {
		engine := NewSecureLiquidEngine()

		template := `<div>{{ message }}</div>`
		data := map[string]interface{}{
			"message": "Hello World",
		}

		result, err := engine.RenderWithTimeout(template, data)
		if err != nil {
			t.Fatalf("Expected no error, got: %v", err)
		}

		if result != "<div>Hello World</div>" {
			t.Errorf("Unexpected result: %s", result)
		}
	})
}

// How long the render of the infinite loop took to time out: a wall-clock bound, so it runs alone on request
// (the cost-tests switch). That it ends with a timeout error is checked in TestSecureLiquidEngine_TimeoutEnforcement.
func TestSecureLiquidEngine_TimeoutEnforcement_InfiniteLoop_Timing(t *testing.T) {
	requireCostTests(t)
	elapsed := renderAnInfiniteLoop(t)
	t.Logf("a render of nested loops of a million turns timed out after %s (bound: 5s of timeout + 1s of tolerance)", elapsed)
	// Should timeout within reasonable time (5 seconds + 1 second tolerance)
	if elapsed > 6*time.Second {
		t.Errorf("Timeout took too long: %v", elapsed)
	}
}

// renderAnInfiniteLoop renders nested loops of a million turns each with the engine's timeout, checks that
// the render ends with a timeout error, and returns how long it took.
func renderAnInfiniteLoop(t *testing.T) time.Duration {
	t.Helper()
	engine := NewSecureLiquidEngine()

	// Template with massive nested loops that should timeout
	template := `
		{% assign limit = 1000000 %}
		{% for i in (1..limit) %}
			{% for j in (1..limit) %}
				<div>{{ i }} - {{ j }}</div>
			{% endfor %}
		{% endfor %}
		`
	data := map[string]interface{}{}

	start := time.Now()
	_, err := engine.RenderWithTimeout(template, data)
	elapsed := time.Since(start)

	// Should timeout
	if err == nil {
		t.Fatal("Expected timeout error, got nil")
	}

	// Should contain timeout message
	if !strings.Contains(err.Error(), "timeout") {
		t.Errorf("Expected timeout error, got: %v", err)
	}
	return elapsed
}

func TestSecureLiquidEngine_TemplateSizeLimit(t *testing.T) {
	t.Run("rejects templates exceeding size limit", func(t *testing.T) {
		engine := NewSecureLiquidEngine()

		// Create a template larger than 100KB
		largeTemplate := strings.Repeat("<div>{{ item }}</div>\n", 10000) // ~200KB
		data := map[string]interface{}{
			"item": "test",
		}

		_, err := engine.RenderWithTimeout(largeTemplate, data)
		if err == nil {
			t.Fatal("Expected size limit error, got nil")
		}

		if !strings.Contains(err.Error(), "exceeds maximum allowed size") {
			t.Errorf("Expected size limit error, got: %v", err)
		}
	})

	t.Run("accepts templates within size limit", func(t *testing.T) {
		engine := NewSecureLiquidEngine()

		// Template under 100KB (about 2KB)
		template := strings.Repeat("<div>{{ item }}</div>\n", 100)
		data := map[string]interface{}{
			"item": "test",
		}

		result, err := engine.RenderWithTimeout(template, data)
		if err != nil {
			t.Fatalf("Expected no error for small template, got: %v", err)
		}

		if !strings.Contains(result, "<div>test</div>") {
			t.Error("Template did not render correctly")
		}
	})

	t.Run("custom size limit works", func(t *testing.T) {
		// Create engine with 1KB limit
		engine := NewSecureLiquidEngineWithOptions(5*time.Second, 1024)

		// Template larger than 1KB but smaller than 100KB
		template := strings.Repeat("<div>test</div>", 100) // ~1.5KB
		data := map[string]interface{}{}

		_, err := engine.RenderWithTimeout(template, data)
		if err == nil {
			t.Fatal("Expected size limit error with custom limit")
		}
	})
}

func TestSecureLiquidEngine_NormalTemplatesWork(t *testing.T) {
	engine := NewSecureLiquidEngine()

	testCases := []struct {
		name     string
		template string
		data     map[string]interface{}
		expected string
	}{
		{
			name:     "simple variable",
			template: "<p>{{ name }}</p>",
			data:     map[string]interface{}{"name": "John"},
			expected: "<p>John</p>",
		},
		{
			name:     "simple loop",
			template: `<ul>{% for item in items %}<li>{{ item }}</li>{% endfor %}</ul>`,
			data:     map[string]interface{}{"items": []string{"one", "two", "three"}},
			expected: "<ul><li>one</li><li>two</li><li>three</li></ul>",
		},
		{
			name:     "conditional",
			template: `{% if show %}<p>Visible</p>{% endif %}`,
			data:     map[string]interface{}{"show": true},
			expected: "<p>Visible</p>",
		},
		{
			name:     "filters",
			template: `{{ text | upcase }}`,
			data:     map[string]interface{}{"text": "hello"},
			expected: "HELLO",
		},
		{
			name:     "nested data",
			template: `<h1>{{ user.name }}</h1><p>{{ user.email }}</p>`,
			data: map[string]interface{}{
				"user": map[string]interface{}{
					"name":  "Jane",
					"email": "jane@example.com",
				},
			},
			expected: "<h1>Jane</h1><p>jane@example.com</p>",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := engine.Render(tc.template, tc.data)
			if err != nil {
				t.Fatalf("Expected no error, got: %v", err)
			}

			if result != tc.expected {
				t.Errorf("Expected %q, got %q", tc.expected, result)
			}
		})
	}
}

func TestSecureLiquidEngine_PanicRecovery(t *testing.T) {
	t.Run("recovers from panics gracefully", func(t *testing.T) {
		engine := NewSecureLiquidEngine()

		// This might cause issues depending on liquid implementation
		// but we should recover from any panic
		template := `{{ nil | upcase }}`
		data := map[string]interface{}{}

		result, err := engine.RenderWithTimeout(template, data)

		// Either returns error or empty result, but should not panic
		// It's ok if it's a rendering error (not a panic)
		if err != nil && !strings.Contains(err.Error(), "panic") && !strings.Contains(err.Error(), "rendering failed") {
			// Non-panic rendering errors are acceptable
			_ = err
		}

		// The important thing is we didn't panic - test passes if we get here
		_ = result
	})
}

func TestSecureLiquidEngine_DeepNesting(t *testing.T) {
	t.Run("handles deep nesting", func(t *testing.T) {
		engine := NewSecureLiquidEngine()

		// Test deep nesting (5 levels)
		template := `
		{% if level1 %}
			{% if level2 %}
				{% if level3 %}
					{% if level4 %}
						{% if level5 %}
							<div>Deep content</div>
						{% endif %}
					{% endif %}
				{% endif %}
			{% endif %}
		{% endif %}
		`
		data := map[string]interface{}{
			"level1": true,
			"level2": true,
			"level3": true,
			"level4": true,
			"level5": true,
		}

		result, err := engine.RenderWithTimeout(template, data)
		if err != nil {
			t.Fatalf("Expected no error for deep nesting, got: %v", err)
		}

		if !strings.Contains(result, "Deep content") {
			t.Error("Deep nesting did not render correctly")
		}
	})
}

func TestSecureLiquidEngine_MemoryExhaustion(t *testing.T) {
	t.Run("large iteration with timeout", func(t *testing.T) {
		engine := NewSecureLiquidEngine()

		// Template that tries to create large strings
		template := `
		{% assign huge = "" %}
		{% for i in (1..10000) %}
			{% assign huge = huge | append: "XXXXXXXXXX" %}
		{% endfor %}
		{{ huge }}
		`
		data := map[string]interface{}{}

		// This should either timeout or complete
		_, err := engine.RenderWithTimeout(template, data)

		// If it times out, that's good (protection working)
		// If it completes, that's also ok (Go Liquid handled it)
		// The important thing is we don't crash
		if err != nil && !strings.Contains(err.Error(), "timeout") && !strings.Contains(err.Error(), "rendering failed") {
			t.Errorf("Unexpected error type: %v", err)
		}
	})
}

func TestSecureLiquidEngine_ErrorMessages(t *testing.T) {
	t.Run("clear error for invalid syntax", func(t *testing.T) {
		engine := NewSecureLiquidEngine()

		// Invalid liquid syntax
		template := `{% for item in items %}<li>{{ item }}</li>` // Missing endfor
		data := map[string]interface{}{"items": []string{"test"}}

		_, err := engine.RenderWithTimeout(template, data)
		if err == nil {
			t.Fatal("Expected error for invalid syntax")
		}

		// Error occurs during parsing, not rendering, so check for parsing error message
		if !strings.Contains(err.Error(), "parsing failed") && !strings.Contains(err.Error(), "rendering failed") {
			t.Errorf("Expected parsing or rendering error, got: %v", err)
		}
	})

	t.Run("clear error for timeout", func(t *testing.T) {
		// Create engine with very short timeout
		engine := NewSecureLiquidEngineWithOptions(10*time.Millisecond, 100*1024)

		// Template with loop that will take longer than 10ms
		template := `{% for i in (1..100000) %}<div>{{ i }}</div>{% endfor %}`
		data := map[string]interface{}{}

		_, err := engine.RenderWithTimeout(template, data)
		if err == nil {
			t.Fatal("Expected timeout error")
		}

		if !strings.Contains(err.Error(), "timeout") || !strings.Contains(err.Error(), "infinite loop") {
			t.Errorf("Expected clear timeout message, got: %v", err)
		}
	})
}

func TestSecureLiquidEngine_EdgeCases(t *testing.T) {
	engine := NewSecureLiquidEngine()

	t.Run("empty template", func(t *testing.T) {
		result, err := engine.Render("", map[string]interface{}{})
		if err != nil {
			t.Fatalf("Expected no error for empty template, got: %v", err)
		}
		if result != "" {
			t.Errorf("Expected empty result, got: %q", result)
		}
	})

	t.Run("nil data", func(t *testing.T) {
		result, err := engine.Render("<p>Static content</p>", nil)
		if err != nil {
			t.Fatalf("Expected no error for nil data, got: %v", err)
		}
		if result != "<p>Static content</p>" {
			t.Errorf("Expected static content, got: %q", result)
		}
	})

	t.Run("empty data map", func(t *testing.T) {
		result, err := engine.Render("<p>{{ missing }}</p>", map[string]interface{}{})
		if err != nil {
			t.Fatalf("Expected no error for empty data, got: %v", err)
		}
		// Liquid renders undefined variables as empty string
		if result != "<p></p>" {
			t.Errorf("Expected empty variable, got: %q", result)
		}
	})

	t.Run("template without liquid markup", func(t *testing.T) {
		result, err := engine.Render("<p>No liquid here</p>", map[string]interface{}{})
		if err != nil {
			t.Fatalf("Expected no error for static template, got: %v", err)
		}
		if result != "<p>No liquid here</p>" {
			t.Errorf("Unexpected result: %q", result)
		}
	})
}

func TestSecureLiquidEngine_RenderLengthLimitStopsRunaway(t *testing.T) {
	renderARunawayLoopUnderTheLengthCap(t)
}

// How long the render took to stop at the length cap: a wall-clock bound, so it runs alone on request
// (the cost-tests switch). That the cap stops the loop and bounds the output is checked in
// TestSecureLiquidEngine_RenderLengthLimitStopsRunaway.
func TestSecureLiquidEngine_RenderLengthLimitStopsRunaway_Timing(t *testing.T) {
	requireCostTests(t)
	elapsed := renderARunawayLoopUnderTheLengthCap(t)
	t.Logf("a loop of 5000 turns under a render-length cap of 5000 bytes stopped after %s (bound: under 2s)", elapsed)
	if elapsed > 2*time.Second {
		t.Errorf("cap fired at the timeout (%v), not early", elapsed)
	}
}

// renderARunawayLoopUnderTheLengthCap renders a loop of 5000 turns under a render-length cap of 5000 bytes,
// checks that the cap stopped the loop and bounded the output, and returns how long the render took.
func renderARunawayLoopUnderTheLengthCap(t *testing.T) time.Duration {
	t.Helper()
	engine := newSecureLiquidEngineWithRenderLength(5000)
	start := time.Now()
	out, err := engine.Render("{% for i in (1..5000) %}0123456789{% endfor %}", map[string]interface{}{})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "Memory limits exceeded") {
		t.Errorf("expected the render-length cap to stop the loop, got %q", out)
	}
	if len(out) > 5000 {
		t.Errorf("output not bounded by the cap: %d bytes", len(out))
	}
	return elapsed
}

func TestSecureLiquidEngine_NormalRenderUnderLimit(t *testing.T) {
	engine := NewSecureLiquidEngine() // 10MB default
	out, err := engine.Render("{% for i in (1..1000) %}{{ i }},{% endfor %}", map[string]interface{}{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(out, "Memory limits exceeded") {
		t.Errorf("a normal render must not hit the cap")
	}
	if !strings.Contains(out, "1,2,3,") {
		t.Errorf("expected rendered sequence, got %q", out[:min(40, len(out))])
	}
}
