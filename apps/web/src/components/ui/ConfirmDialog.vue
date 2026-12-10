<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import Modal from './Modal.vue'
import Button from './Button.vue'
import ErrorText from './ErrorText.vue'

// Destructive confirmation. When `typeToConfirm` is set the user must type it exactly.
const props = defineProps<{ open: boolean; title: string; message: string; confirmLabel?: string; typeToConfirm?: string; busy?: boolean; error?: unknown }>()
const emit = defineEmits<{ close: []; confirm: [] }>()
const typed = ref('')
watch(
  () => props.open,
  () => (typed.value = ''),
)
const ok = computed(() => !props.typeToConfirm || typed.value === props.typeToConfirm)
</script>

<template>
  <Modal :open="props.open" :title="props.title" @close="emit('close')">
    <p class="text-sm">{{ props.message }}</p>
    <div v-if="props.typeToConfirm" class="space-y-1">
      <label for="confirm-input">Type <span class="font-mono">{{ props.typeToConfirm }}</span> to confirm</label>
      <input id="confirm-input" v-model="typed" class="w-full" autocomplete="off" />
    </div>
    <ErrorText :error="props.error" />
    <template #footer>
      <Button @click="emit('close')">Cancel</Button>
      <Button variant="danger" :disabled="!ok" :loading="props.busy" @click="emit('confirm')">{{ props.confirmLabel ?? 'Confirm' }}</Button>
    </template>
  </Modal>
</template>
