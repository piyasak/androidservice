<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '@/api/client'
import type { Device, Image, Profile } from '@/api/types'
import { parseLabels } from '@/lib/format'
import Modal from '@/components/ui/Modal.vue'
import Button from '@/components/ui/Button.vue'
import Field from '@/components/ui/Field.vue'
import ErrorText from '@/components/ui/ErrorText.vue'

const props = defineProps<{ open: boolean }>()
const emit = defineEmits<{ close: []; created: [Device] }>()
const profiles = ref<Profile[]>([])
const images = ref<Image[]>([])
const name = ref('')
const profileId = ref('')
const imageId = ref('')
const labels = ref('')
const start = ref(true)
const busy = ref(false)
const error = ref<unknown>(null)
let idemKey = ''

watch(
  () => props.open,
  async (open) => {
    if (!open) return
    error.value = null
    idemKey = crypto.randomUUID?.() ?? String(Date.now())
    try {
      const [p, i] = await Promise.all([api.get<{ items: Profile[] }>('/profiles'), api.get<{ items: Image[] }>('/images')])
      profiles.value = p.items
      images.value = i.items
      profileId.value ||= p.items[0]?.id ?? ''
      pickCompatibleImage()
    } catch (e) {
      error.value = e
    }
  },
)

// Keep the selected image compatible with the profile's ABI (prefer the mock engine for demos).
function pickCompatibleImage() {
  const abi = profiles.value.find((p) => p.id === profileId.value)?.abi
  const current = images.value.find((i) => i.id === imageId.value)
  if (current && current.approved && current.abi === abi) return
  const candidates = images.value.filter((i) => i.approved && i.abi === abi)
  imageId.value = (candidates.find((i) => i.engine !== 'mock') ?? candidates[0])?.id ?? images.value.find((i) => i.approved)?.id ?? ''
}
watch(profileId, () => pickCompatibleImage())

const selectedImage = computed(() => images.value.find((i) => i.id === imageId.value))
const selectedProfile = computed(() => profiles.value.find((p) => p.id === profileId.value))
const abiMismatch = computed(() => selectedImage.value && selectedProfile.value && selectedImage.value.abi !== selectedProfile.value.abi)

async function submit() {
  const parsed = parseLabels(labels.value)
  if (typeof parsed === 'string') {
    error.value = parsed
    return
  }
  busy.value = true
  error.value = null
  try {
    const out = await api.post<{ device: Device }>(
      '/devices',
      { name: name.value.trim(), profile_id: profileId.value, image_id: imageId.value, labels: parsed, start: start.value },
      { idempotencyKey: idemKey },
    )
    emit('created', out.device)
    name.value = ''
    labels.value = ''
  } catch (e) {
    error.value = e
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Modal :open="props.open" title="Create device" @close="emit('close')">
    <form id="create-device" class="space-y-3" @submit.prevent="submit">
      <Field label="Name" for="dev-name" hint="Letters, digits, dot, dash, underscore.">
        <input id="dev-name" v-model="name" required maxlength="64" class="w-full" />
      </Field>
      <Field label="Profile" for="dev-profile">
        <select id="dev-profile" v-model="profileId" class="w-full" required>
          <option v-for="p in profiles" :key="p.id" :value="p.id">{{ p.name }} — {{ p.cpu_cores }} vCPU, {{ p.ram_mb }} MB, {{ p.width }}×{{ p.height }}, {{ p.abi }}</option>
        </select>
      </Field>
      <Field label="Android image" for="dev-image" hint="Only approved images can be used. Approve images in Catalog.">
        <select id="dev-image" v-model="imageId" class="w-full" required>
          <option v-for="i in images" :key="i.id" :value="i.id" :disabled="!i.approved">
            {{ i.name }} ({{ i.engine }}, {{ i.abi }}){{ i.approved ? '' : ' — not approved' }}
          </option>
        </select>
      </Field>
      <p v-if="abiMismatch" class="text-xs text-warn">Profile and image ABIs differ; placement will reject this combination.</p>
      <p v-if="selectedImage?.engine === 'mock'" class="text-xs text-muted">This image uses the <b>mock</b> engine: the device is simulated and labelled MOCK.</p>
      <Field label="Labels" for="dev-labels" hint="Comma separated key=value, used to target runs (e.g. pool=qa).">
        <input id="dev-labels" v-model="labels" placeholder="pool=qa, team=mobile" class="w-full" />
      </Field>
      <label class="flex items-center gap-2 font-normal"><input v-model="start" type="checkbox" /> Start after creation</label>
      <ErrorText :error="error" />
    </form>
    <template #footer>
      <Button @click="emit('close')">Cancel</Button>
      <Button type="submit" form="create-device" variant="primary" :loading="busy">Create</Button>
    </template>
  </Modal>
</template>
