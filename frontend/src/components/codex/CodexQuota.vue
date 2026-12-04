<script setup lang="ts">
import { computed } from 'vue'
const props=defineProps<{label:string;value:number|string|null|undefined;hint?:string;compact?:boolean}>()
const amount=computed(()=>props.value===null||props.value===undefined?null:Math.max(0,Math.min(100,Number(props.value))))
</script>
<template><div :class="compact?'space-y-2':'rounded-xl border border-gray-100 bg-gray-50/70 p-4 dark:border-dark-700/60 dark:bg-dark-900/40'"><div class="flex items-center justify-between gap-3 text-sm"><span class="text-gray-500 dark:text-dark-300">{{label}}</span><span class="font-semibold tabular-nums text-gray-900 dark:text-white">{{amount===null?'—':amount+'%'}}</span></div><div class="mt-2.5 overflow-hidden rounded-full bg-gray-200 dark:bg-dark-700" :class="compact?'h-1.5':'h-2'"><div class="h-full rounded-full transition-all" :class="(amount||0)>=90?'bg-red-500':(amount||0)>=70?'bg-amber-500':'bg-emerald-500'" :style="{width:(amount||0)+'%'}" /></div><p v-if="hint" class="mt-2 text-xs text-gray-400">{{hint}}</p></div></template>
