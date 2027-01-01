#!/bin/bash

# Copyright 2025 Liam White
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# v1 shell wrapper. Source from bash or zsh; no JSON parser or eval is needed.
# Usage: source this file or add the workstreams function to your shell profile.

workstreams() {
    local context_file exit_code context_key context_value
    context_file=$(mktemp) || return 1
    command workstreams --context-file "$context_file" --context-format nul "$@"
    exit_code=$?
    if [[ "$exit_code" == 0 && -s "$context_file" ]]; then
        while IFS= read -r -d '' context_key && IFS= read -r -d '' context_value; do
            if [[ "$context_key" == __cwd ]]; then
                if ! cd -- "$context_value"; then
                    rm -f "$context_file"
                    return 1
                fi
            else
                case "$context_key" in
                    WORKSTREAM_HOME|WORKSTREAM_TYPE|WORKSTREAM_ID|WORKSTREAM_KEY|WORKSTREAM_DIR|WORKSTREAM_FEATURE_ID|WORKSTREAM_FEATURE_KEY|WORKSTREAM_FEATURE_DIR)
                        if [[ -n "$context_value" ]]; then export "$context_key=$context_value"; else unset "$context_key"; fi
                        ;;
                    *) rm -f "$context_file"; return 1 ;;
                esac
            fi
        done < "$context_file"
    fi
    rm -f "$context_file"
    return "$exit_code"
}
