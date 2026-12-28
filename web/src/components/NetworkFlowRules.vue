<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useToast } from 'primevue/usetoast'
import axios from 'axios'
import { api, errorMessage } from '../api/client'
import Button from 'primevue/button'
import Message from 'primevue/message'
import Skeleton from 'primevue/skeleton'
import Tag from 'primevue/tag'

interface RuleError {
  line: number
  col: number
  message: string
}

const props = defineProps<{ networkId: string }>()

const toast = useToast()

const loading = ref(true)
const saving = ref(false)
const source = ref('')
const savedSource = ref('')
const ruleCount = ref(0)
// generated means no stored script matched the compiled rules and this
// one was reconstructed from them, so it carries no comments.
const generated = ref(false)
const syntaxError = ref<RuleError | null>(null)

const dirty = computed(() => source.value !== savedSource.value)

const errorLine = computed(() => {
  if (!syntaxError.value) return ''
  return source.value.split('\n')[syntaxError.value.line - 1] ?? ''
})

// ---- syntax highlighting -----------------------------------------
//
// The rules language has no string literals and no multi-line
// constructs, which makes a line-at-a-time highlighter enough and
// keeps a code-editor dependency out of the bundle. The coloured
// layer sits behind a transparent textarea, so the browser keeps
// doing the editing and this only has to paint.

const ACTIONS = new Set(['accept', 'drop', 'break', 'tee', 'watch', 'redirect'])
const OPERATORS = new Set(['and', 'or', 'not'])
const MATCHES = new Set([
  'ethertype', 'ipprotocol', 'ipsrc', 'ipdest', 'sport', 'dport', 'chr',
  'ztsrc', 'ztdest', 'macsrc', 'macdest', 'icmp', 'iptos', 'random',
  'tand', 'tor', 'txor', 'tdiff', 'tseq',
])
const VALUES = new Set([
  'ipv4', 'ipv6', 'arp', 'rarp', 'atalk', 'aarp', 'ipx_a', 'ipx_b', 'wol',
  'icmp4', 'igmp', 'tcp', 'udp', 'esp', 'ah', 'icmpv6', 'icmp6', 'sctp',
  'inbound', 'multicast', 'broadcast', 'ipauth', 'macauth',
  'tcp_fin', 'tcp_syn', 'tcp_rst', 'tcp_psh', 'tcp_ack', 'tcp_urg',
  'tcp_ece', 'tcp_cwr', 'tcp_ns', 'tcp_rs2', 'tcp_rs1', 'tcp_rs0',
])

function esc(s: string): string {
  return s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
}

function classify(token: string): string {
  if (token === ';') return `<span class="t-punc">;</span>`
  const word = token.toLowerCase()
  if (ACTIONS.has(word)) return `<span class="t-action">${esc(token)}</span>`
  if (OPERATORS.has(word)) return `<span class="t-op">${esc(token)}</span>`
  if (MATCHES.has(word)) return `<span class="t-match">${esc(token)}</span>`
  if (VALUES.has(word)) return `<span class="t-value">${esc(token)}</span>`
  if (/^\d/.test(token)) return `<span class="t-num">${esc(token)}</span>`
  return esc(token)
}

function highlightLine(line: string): string {
  // Anything from the first "#" is a comment: no quoting rules to get
  // in the way, so a plain index is correct here.
  const hash = line.indexOf('#')
  const code = hash >= 0 ? line.slice(0, hash) : line
  const comment = hash >= 0 ? line.slice(hash) : ''

  let out = ''
  let last = 0
  // Words, numeric literals (which also covers CIDRs, ranges and hex)
  // and the statement terminator.
  const re = /[A-Za-z_][A-Za-z0-9_]*|\d[\dA-Fa-f.:/x-]*|;/g
  let m: RegExpExecArray | null
  while ((m = re.exec(code)) !== null) {
    out += esc(code.slice(last, m.index))
    out += classify(m[0])
    last = m.index + m[0].length
  }
  out += esc(code.slice(last))

  if (comment) out += `<span class="t-comment">${esc(comment)}</span>`
  return out
}

// The trailing newline keeps the painted layer exactly as tall as the
// textarea, so the two never drift apart when scrolled to the bottom.
const highlighted = computed(() => source.value.split('\n').map(highlightLine).join('\n') + '\n')

const lineCount = computed(() => source.value.split('\n').length)

const textarea = ref<HTMLTextAreaElement>()
const painted = ref<HTMLElement>()
const gutter = ref<HTMLElement>()

function syncScroll() {
  const ta = textarea.value
  if (!ta) return
  if (painted.value) {
    painted.value.scrollTop = ta.scrollTop
    painted.value.scrollLeft = ta.scrollLeft
  }
  if (gutter.value) gutter.value.scrollTop = ta.scrollTop
}

// Editing changes the painted layer's height, so re-sync afterwards
// rather than only on scroll events.
watch(source, () => nextTick(syncScroll))

async function load() {
  loading.value = true
  syntaxError.value = null
  try {
    const { data } = await api.get(`/networks/${props.networkId}/rules`)
    source.value = data.source
    savedSource.value = data.source
    ruleCount.value = (data.rules || []).length
    generated.value = !!data.generated
  } catch (err) {
    toast.add({ severity: 'error', summary: 'Could not load flow rules', detail: errorMessage(err), life: 5000 })
  } finally {
    loading.value = false
  }
}

onMounted(load)

async function save() {
  saving.value = true
  syntaxError.value = null
  try {
    const { data } = await api.put(`/networks/${props.networkId}/rules`, { source: source.value })
    savedSource.value = source.value
    ruleCount.value = (data.rules || []).length
    generated.value = !!data.generated
    toast.add({
      severity: 'success',
      summary: `Flow rules saved (${ruleCount.value} ${ruleCount.value === 1 ? 'rule' : 'rules'})`,
      life: 2500,
    })
  } catch (err) {
    // A syntax error comes back with a position; show it inline rather
    // than as a toast that scrolls away while you are fixing it.
    if (axios.isAxiosError(err) && err.response?.status === 422) {
      const details = err.response.data?.details as RuleError | undefined
      if (details) {
        syntaxError.value = details
        goToLine(details.line)
        return
      }
    }
    toast.add({ severity: 'error', summary: 'Could not save flow rules', detail: errorMessage(err), life: 5000 })
  } finally {
    saving.value = false
  }
}

// goToLine puts the caret on the reported line, so fixing a syntax
// error does not start with scrolling to find it.
function goToLine(line: number) {
  const ta = textarea.value
  if (!ta) return
  const lines = source.value.split('\n')
  const offset = lines.slice(0, line - 1).reduce((n, l) => n + l.length + 1, 0)
  ta.focus()
  ta.setSelectionRange(offset, offset + (lines[line - 1]?.length ?? 0))
  const lineHeight = ta.scrollHeight / Math.max(lines.length, 1)
  ta.scrollTop = Math.max(0, (line - 3) * lineHeight)
  syncScroll()
}

// Tab indents instead of leaving the editor: rule scripts are indented
// by convention and the textarea is the only place to type them.
function onTab(event: KeyboardEvent) {
  const ta = textarea.value
  if (!ta) return
  event.preventDefault()
  const { selectionStart: start, selectionEnd: end } = ta
  source.value = source.value.slice(0, start) + '\t' + source.value.slice(end)
  nextTick(() => ta.setSelectionRange(start + 1, start + 1))
}

function revert() {
  source.value = savedSource.value
  syntaxError.value = null
}
</script>

<template>
  <div v-if="loading">
    <Skeleton height="2rem" style="margin-bottom: 14px" />
    <Skeleton height="18rem" />
  </div>

  <template v-else>
    <div class="zp-card">
      <div class="zp-page-header" style="margin-bottom: 10px">
        <div>
          <p class="zp-card-title" style="margin-bottom: 4px">Flow rules</p>
          <p class="zp-page-subtitle" style="margin: 0">
            Every member enforces these rules, so they are this network's access control.
            <a href="https://docs.zerotier.com/rules" target="_blank" rel="noopener">Syntax reference</a>
          </p>
        </div>
        <div class="zp-actions">
          <Tag severity="secondary" :value="`${ruleCount} compiled ${ruleCount === 1 ? 'rule' : 'rules'}`" />
        </div>
      </div>

      <Message v-if="generated" severity="warn" :closable="false" style="margin-bottom: 12px">
        No saved script matches this network's current rules, so this one was reconstructed from
        them -- usually because the network has not been edited here yet, or its rules were changed
        outside ztpanel. It is accurate, but carries no comments. Once you save, your script is kept
        as written, comments and all.
      </Message>

      <Message v-if="syntaxError" severity="error" :closable="false" style="margin-bottom: 12px">
        <strong>Line {{ syntaxError.line }}, column {{ syntaxError.col }}:</strong>
        {{ syntaxError.message }}
        <pre v-if="errorLine" class="rule-error-line">{{ errorLine }}</pre>
        Nothing was saved; the rules currently in place are unchanged.
      </Message>

      <div class="rule-editor">
        <div ref="gutter" class="rule-gutter" aria-hidden="true">
          <div
            v-for="n in lineCount"
            :key="n"
            :class="['rule-lineno', { 'is-error': syntaxError?.line === n }]"
          >{{ n }}</div>
        </div>
        <div class="rule-code">
          <pre ref="painted" class="rule-painted" aria-hidden="true" v-html="highlighted"></pre>
          <textarea
            ref="textarea"
            v-model="source"
            class="rule-input"
            spellcheck="false"
            autocapitalize="off"
            autocorrect="off"
            aria-label="Flow rules script"
            @scroll="syncScroll"
            @keydown.tab="onTab"
          ></textarea>
        </div>
      </div>

      <div class="zp-row" style="margin-top: 12px; justify-content: space-between">
        <span class="zp-page-subtitle" style="margin: 0">
          {{ dirty ? 'Unsaved changes' : 'Saved' }}
        </span>
        <div class="zp-actions">
          <Button label="Revert" severity="secondary" outlined :disabled="!dirty || saving" @click="revert" />
          <Button label="Save flow rules" icon="pi pi-check" :loading="saving" :disabled="!dirty" @click="save" />
        </div>
      </div>
    </div>
  </template>
</template>

<style scoped>
/* The painted layer and the textarea have to agree on every metric
   that affects where a glyph lands, or the caret drifts away from the
   text it is sitting in. */
.rule-editor {
  --rule-font: var(--zp-font-mono);
  --rule-size: 13px;
  --rule-leading: 1.6;
  --rule-pad: 12px;

  display: flex;
  border: 1px solid var(--zp-border);
  border-radius: var(--zp-radius);
  background: var(--zp-surface);
  overflow: hidden;
  height: 28rem;
}

.rule-gutter {
  flex: 0 0 auto;
  padding: var(--rule-pad) 10px var(--rule-pad) 14px;
  overflow: hidden;
  text-align: right;
  user-select: none;
  background: var(--zp-bg);
  border-right: 1px solid var(--zp-border);
  font-family: var(--rule-font);
  font-size: var(--rule-size);
  line-height: var(--rule-leading);
  color: var(--zp-text-muted);
}

.rule-lineno.is-error {
  color: #dc2626;
  font-weight: 700;
}

.rule-code {
  position: relative;
  flex: 1 1 auto;
  min-width: 0;
}

.rule-painted,
.rule-input {
  position: absolute;
  inset: 0;
  margin: 0;
  padding: var(--rule-pad);
  border: 0;
  font-family: var(--rule-font);
  font-size: var(--rule-size);
  line-height: var(--rule-leading);
  tab-size: 4;
  white-space: pre;
  overflow-wrap: normal;
}

.rule-painted {
  overflow: hidden;
  pointer-events: none;
  color: var(--zp-text);
}

.rule-input {
  overflow: auto;
  resize: none;
  background: transparent;
  /* The text itself is drawn by the layer underneath; only the caret
     and the selection come from the textarea. */
  color: transparent;
  caret-color: var(--zp-text);
}

.rule-input::selection {
  background: rgba(37, 99, 235, 0.22);
}

.rule-input:focus {
  outline: 2px solid var(--p-primary-500, #2563eb);
  outline-offset: -2px;
}

/* Below 16px iOS zooms in when a text field takes focus, which is why
   the rest of the app pins inputs to 16px. Both layers read the same
   variable, so they keep lining up. */
@media (max-width: 768px) {
  .rule-editor {
    --rule-size: 16px;
    height: 22rem;
  }
}

/* The painted spans are produced by v-html, so they never carry this
   component's scope attribute. Without :deep() these rules compile to
   ".t-comment[data-v-...]" and match nothing at all. */
.rule-painted :deep(.t-comment) { color: #94a3b8; font-style: italic; }
.rule-painted :deep(.t-action)  { color: #9333ea; font-weight: 600; }
.rule-painted :deep(.t-op)      { color: #2563eb; }
.rule-painted :deep(.t-match)   { color: #0f766e; }
.rule-painted :deep(.t-value)   { color: #15803d; }
.rule-painted :deep(.t-num)     { color: #b45309; }
.rule-painted :deep(.t-punc)    { color: #64748b; }

.rule-error-line {
  font-family: var(--zp-font-mono);
  font-size: 12px;
  margin: 8px 0 4px;
  padding: 6px 10px;
  border-radius: 6px;
  background: rgba(0, 0, 0, 0.18);
  overflow-x: auto;
}
</style>
