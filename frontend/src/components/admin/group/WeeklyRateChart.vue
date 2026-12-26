<template>
  <div ref="container" class="min-w-0">
    <svg
      :viewBox="`0 0 ${width} 184`"
      class="block w-full cursor-crosshair select-none text-gray-500 dark:text-gray-400"
      style="touch-action: pan-y"
      role="img"
      :aria-label="label"
      @pointerdown="select"
      @pointermove="drag"
    >
      <g v-for="band in bands" :key="band.from">
        <rect :x="x(band.from)" y="12" :width="x(band.to) - x(band.from)" height="144"
          :fill="band.color" fill-opacity=".11" />
      </g>
      <g v-for="(tick, i) in ticks" :key="i">
        <line :x1="x(tick.at)" :x2="x(tick.at)" y1="12" y2="156" stroke="currentColor" stroke-opacity=".11" />
        <text v-if="width >= 400 || i % 2 === 0 || i === ticks.length - 1"
          :x="x(tick.at)" y="175" font-size="11" text-anchor="middle" fill="currentColor">{{ tick.label }}</text>
      </g>
      <g v-for="i in [0, 1, 2, 3, 4]" :key="i">
        <line :x1="left" :x2="x(1)" :y1="y(i / 4)" :y2="y(i / 4)"
          stroke="currentColor" :stroke-opacity="baseline && i === 2 ? 0.55 : 0.17"
          :stroke-dasharray="baseline && i === 2 ? '4 4' : undefined" />
        <text :x="left - 7" :y="y(i / 4) + 4" text-anchor="end" fill="currentColor"
          font-size="11">{{ formatY(i / 4) }}</text>
      </g>
      <polygon v-if="fillBetween && secondary" :points="points([...line, ...secondary.slice().reverse()])"
        :fill="color" opacity=".22" />
      <polyline v-if="secondary" :points="points(secondary)" fill="none"
        :stroke="fillBetween ? color : 'currentColor'" stroke-width="1.6" stroke-dasharray="5 4" opacity=".8" />
      <polyline :points="points(line)" fill="none" :stroke="color" stroke-linejoin="round"
        stroke-width="2.5" stroke-linecap="round" />
      <line :x1="x(cursor)" :x2="x(cursor)" y1="12" y2="156" stroke="currentColor" stroke-dasharray="3 3" />
      <line v-if="marker != null && actual != null" :x1="x(cursor)" :x2="x(cursor)"
        :y1="y(marker)" :y2="y(actual)" stroke="#e98b20" stroke-width="2" />
      <circle v-if="marker != null" :cx="x(cursor)" :cy="y(marker)" r="4.6"
        :fill="color" stroke="white" stroke-width="1.6" />
      <path v-if="actual != null" :transform="`translate(${x(cursor)} ${y(actual)})`"
        d="M 0 -6 L 6 0 L 0 6 L -6 0 Z" stroke="white" stroke-width="1.4" fill="#e98b20" />
    </svg>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useElementSize } from '@vueuse/core'

// Coordinates are normalized to [0, 1] in both dimensions.
type Point = { x: number; y: number }
const props = defineProps<{
  label: string
  color: string
  line: Point[]
  secondary?: Point[]
  fillBetween?: boolean
  baseline?: boolean
  ticks: { at: number; label: string }[]
  bands: { from: number; to: number; color: string }[]
  formatY: (value: number) => string
  cursor: number
  marker: number | null
  actual?: number
}>()
const emit = defineEmits<{ select: [fraction: number] }>()
const container = ref<HTMLElement>()
const size = useElementSize(container)
const width = computed(() => Math.max(size.width.value || 560, 300))
const left = computed(() => Math.max(43, 10 + props.formatY(1).length * 7))
const x = (value: number) => left.value + value * (width.value - left.value - 22)
const y = (value: number) => 156 - value * 144
const points = (values: Point[]) => values.map(p => x(p.x).toFixed(2) + ',' + y(p.y).toFixed(2)).join(' ')

function select(event: PointerEvent) {
  const svg = event.currentTarget as SVGSVGElement
  if (event.type === 'pointerdown') svg.setPointerCapture(event.pointerId)
  const bounds = svg.getBoundingClientRect()
  const px = (event.clientX - bounds.left) * width.value / bounds.width
  emit('select', Math.max(0, Math.min(1, (px - left.value) / (x(1) - left.value))))
}

function drag(event: PointerEvent) {
  if ((event.currentTarget as SVGSVGElement).hasPointerCapture(event.pointerId)) select(event)
}
</script>
