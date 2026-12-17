// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package detect

import (
	"testing"
)

// =============================================================================
// LANGUAGE DETECTION TESTS
// =============================================================================

func TestDetectLanguage_Python(t *testing.T) {
	t.Parallel()
	code := `
import os
from pathlib import Path

def hello():
    print("hello world")

if __name__ == "__main__":
    hello()
`
	result := DetectLanguage(code)
	if result.Language != "python" {
		t.Errorf("language = %q, want python", result.Language)
	}
	if result.Confidence < 0.5 {
		t.Errorf("confidence = %f, want >= 0.5", result.Confidence)
	}
}

func TestDetectLanguage_Go(t *testing.T) {
	t.Parallel()
	code := `
package main

import (
	"fmt"
)

func main() {
	fmt.Println("hello")
}
`
	result := DetectLanguage(code)
	if result.Language != "go" {
		t.Errorf("language = %q, want go", result.Language)
	}
	if result.Confidence < 0.5 {
		t.Errorf("confidence = %f, want >= 0.5", result.Confidence)
	}
}

func TestDetectLanguage_Rust(t *testing.T) {
	t.Parallel()
	code := `
use std::io;

fn main() {
    let mut input = String::new();
    println!("Enter something:");
    io::stdin().read_line(&mut input).unwrap();
}
`
	result := DetectLanguage(code)
	if result.Language != "rust" {
		t.Errorf("language = %q, want rust", result.Language)
	}
}

func TestDetectLanguage_JavaScript(t *testing.T) {
	t.Parallel()
	code := `
const express = require('express');
const app = express();

app.get('/', (req, res) => {
    console.log('request received');
    res.send('Hello');
});

module.exports = app;
`
	result := DetectLanguage(code)
	if result.Language != "javascript" {
		t.Errorf("language = %q, want javascript", result.Language)
	}
}

func TestDetectLanguage_TypeScript(t *testing.T) {
	t.Parallel()
	code := `
export interface User {
    name: string;
    age: number;
    active: boolean;
}

export type UserList = readonly User[];
`
	result := DetectLanguage(code)
	if result.Language != "typescript" {
		t.Errorf("language = %q, want typescript", result.Language)
	}
}

func TestDetectLanguage_Java(t *testing.T) {
	t.Parallel()
	code := `
import java.util.ArrayList;

public class Main {
    public static void main(String[] args) {
        System.out.println("Hello, World!");
    }
}
`
	result := DetectLanguage(code)
	if result.Language != "java" {
		t.Errorf("language = %q, want java", result.Language)
	}
}

func TestDetectLanguage_C(t *testing.T) {
	t.Parallel()
	code := `
#include <stdio.h>
#include <stdlib.h>

int main(int argc, char *argv[]) {
    printf("Hello, World!\n");
    return 0;
}
`
	result := DetectLanguage(code)
	if result.Language != "c" {
		t.Errorf("language = %q, want c", result.Language)
	}
}

func TestDetectLanguage_CPP(t *testing.T) {
	t.Parallel()
	code := `
#include <iostream>
#include <vector>

int main() {
    std::vector<int> nums = {1, 2, 3};
    std::cout << "Hello" << std::endl;
    return 0;
}
`
	result := DetectLanguage(code)
	if result.Language != "cpp" {
		t.Errorf("language = %q, want cpp", result.Language)
	}
}

func TestDetectLanguage_Ruby(t *testing.T) {
	t.Parallel()
	code := `
require 'json'

class Greeter
  attr_accessor :name

  def greet
    puts "Hello, #{name}"
  end
end
`
	result := DetectLanguage(code)
	if result.Language != "ruby" {
		t.Errorf("language = %q, want ruby", result.Language)
	}
}

func TestDetectLanguage_SQL(t *testing.T) {
	t.Parallel()
	code := `
SELECT u.name, u.email
FROM users u
JOIN orders o ON u.id = o.user_id
WHERE o.total > 100
GROUP BY u.name, u.email
ORDER BY u.name;
`
	result := DetectLanguage(code)
	if result.Language != "sql" {
		t.Errorf("language = %q, want sql", result.Language)
	}
}

func TestDetectLanguage_Shell(t *testing.T) {
	t.Parallel()
	code := `
#!/bin/bash

echo "Installing dependencies"
sudo apt-get update
sudo apt-get install -y build-essential

export PATH=$HOME/bin:$PATH
`
	result := DetectLanguage(code)
	if result.Language != "shell" {
		t.Errorf("language = %q, want shell", result.Language)
	}
}

func TestDetectLanguage_YAML(t *testing.T) {
	t.Parallel()
	code := `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: my-app
spec:
  replicas: 3
`
	result := DetectLanguage(code)
	if result.Language != "yaml" {
		t.Errorf("language = %q, want yaml", result.Language)
	}
}

func TestDetectLanguage_HTML(t *testing.T) {
	t.Parallel()
	code := `
<!DOCTYPE html>
<html lang="en">
<head>
    <title>Test</title>
</head>
<body>
    <div class="container">
        <p>Hello</p>
    </div>
</body>
</html>
`
	result := DetectLanguage(code)
	if result.Language != "html" {
		t.Errorf("language = %q, want html", result.Language)
	}
}

func TestDetectLanguage_CSS(t *testing.T) {
	t.Parallel()
	code := `
.container {
    display: flex;
    margin: 0 auto;
    padding: 20px;
    background-color: #fff;
    border-radius: 8px;
    font-size: 16px;
}

@media (max-width: 768px) {
    .container {
        padding: 10px;
    }
}
`
	result := DetectLanguage(code)
	if result.Language != "css" {
		t.Errorf("language = %q, want css", result.Language)
	}
}

func TestDetectLanguage_Dart(t *testing.T) {
	t.Parallel()
	code := `
import 'package:flutter/material.dart';

class MyApp extends StatelessWidget {
  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      home: Scaffold(body: Text('Hello')),
    );
  }
}
`
	result := DetectLanguage(code)
	if result.Language != "dart" {
		t.Errorf("language = %q, want dart", result.Language)
	}
}

func TestDetectLanguage_Swift(t *testing.T) {
	t.Parallel()
	code := `
import SwiftUI

struct ContentView: View {
    var body: some View {
        Text("Hello")
    }
}

func fetchData() -> String {
    guard let url = URL(string: "https://example.com") else {
        return ""
    }
    return url.absoluteString
}
`
	result := DetectLanguage(code)
	if result.Language != "swift" {
		t.Errorf("language = %q, want swift", result.Language)
	}
}

func TestDetectLanguage_Kotlin(t *testing.T) {
	t.Parallel()
	code := `
import kotlin.collections.map

data class User(val name: String, val age: Int)

fun main() {
    val users = listOf(User("Alice", 30))
    users.firstOrNull()?.let {
        println(it.name)
    }
}
`
	result := DetectLanguage(code)
	if result.Language != "kotlin" {
		t.Errorf("language = %q, want kotlin", result.Language)
	}
}

// =============================================================================
// SHEBANG DETECTION
// =============================================================================

func TestDetectLanguage_ShebangPython(t *testing.T) {
	t.Parallel()
	code := "#!/usr/bin/env python3\nprint('hello')\n"
	result := DetectLanguage(code)
	if result.Language != "python" {
		t.Errorf("language = %q, want python", result.Language)
	}
	if result.Confidence < 0.9 {
		t.Errorf("shebang confidence = %f, want >= 0.9", result.Confidence)
	}
}

func TestDetectLanguage_ShebangBash(t *testing.T) {
	t.Parallel()
	code := "#!/bin/bash\necho hello\n"
	result := DetectLanguage(code)
	if result.Language != "shell" {
		t.Errorf("language = %q, want shell", result.Language)
	}
}

func TestDetectLanguage_ShebangNode(t *testing.T) {
	t.Parallel()
	code := "#!/usr/bin/env node\nconsole.log('hello')\n"
	result := DetectLanguage(code)
	if result.Language != "javascript" {
		t.Errorf("language = %q, want javascript", result.Language)
	}
}

func TestDetectLanguage_ShebangRuby(t *testing.T) {
	t.Parallel()
	code := "#!/usr/bin/ruby\nputs 'hello'\n"
	result := DetectLanguage(code)
	if result.Language != "ruby" {
		t.Errorf("language = %q, want ruby", result.Language)
	}
}

// =============================================================================
// CONFIDENCE SCORING
// =============================================================================

func TestDetectLanguage_HighConfidenceDistinctiveCode(t *testing.T) {
	t.Parallel()
	// Very distinctive Go code.
	code := `
package main

import (
	"fmt"
)

func main() {
	ch := make(chan int)
	go func() {
		defer close(ch)
		ch <- 42
	}()
	fmt.Println(<-ch)
}
`
	result := DetectLanguage(code)
	if result.Confidence < 0.7 {
		t.Errorf("distinctive Go code confidence = %f, want >= 0.7", result.Confidence)
	}
}

func TestDetectLanguage_LowConfidenceAmbiguous(t *testing.T) {
	t.Parallel()
	// Very short/ambiguous snippet.
	code := "x = 1\n"
	result := DetectLanguage(code)
	if result.Confidence > 0.5 {
		t.Errorf("ambiguous code confidence = %f, want <= 0.5", result.Confidence)
	}
}

// =============================================================================
// EDGE CASES
// =============================================================================

func TestDetectLanguage_EmptyCode(t *testing.T) {
	t.Parallel()
	result := DetectLanguage("")
	if result.Language != "unknown" {
		t.Errorf("language = %q, want unknown", result.Language)
	}
	if result.Confidence != 0.0 {
		t.Errorf("confidence = %f, want 0.0", result.Confidence)
	}
}

func TestDetectLanguage_WhitespaceOnly(t *testing.T) {
	t.Parallel()
	result := DetectLanguage("   \n\n  \t  \n")
	if result.Language != "unknown" {
		t.Errorf("language = %q, want unknown", result.Language)
	}
}

func TestDetectLanguage_JSON(t *testing.T) {
	t.Parallel()
	code := `{
  "name": "test",
  "version": "1.0.0",
  "dependencies": {
    "express": "^4.18.0"
  }
}
`
	result := DetectLanguage(code)
	if result.Language != "json" {
		t.Errorf("language = %q, want json", result.Language)
	}
}
