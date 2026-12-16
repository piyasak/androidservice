<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '@/api/client'
import type { Device, Image, Profile, Worker } from '@/api/types'
import { parseLabels } from '@/lib/format'
import { availability, canRun, defaultImage, notEnforced, profileFit, type Availability } from '@/lib/availability'
import { useSession } from '@/stores/session'
import Modal from '@/components/ui/Modal.vue'
import Button from '@/components/ui/Button.vue'
import Field from '@/components/ui/Field.vue'
import ErrorText from '@/components/ui/ErrorText.vue'

const props = defineProps<{ open: boolean }>()
const s = useSession()
const emit = defineEmits<{ close: []; created: [Device] }>()
const profiles = ref<Profile[]>([])
const images = ref<Image[]>([])
// What the workers can run right now (null: unknown, then nothing is ruled out).
const avail = ref<Availability | null>(null)
const workers = ref<Worker[] | null>(null)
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
      const [p, i, w] = await Promise.all([
        api.get<{ items: Profile[] }>('/profiles'),
        api.get<{ items: Image[] }>('/images'),
        api.get<{ items: Worker[] }>('/workers').catch(() => null),
      ])
      profiles.value = p.items
      images.value = i.items
      workers.value = w ? w.items : null
      avail.value = w ? availability(w.items) : null
      // The workspace's default template if something here can run it, else the mid-range phone, else the
      // first template that runs.
      const usable = p.items.filter((x) => !profileFit(x, workers.value))
      profileId.value ||= (usable.find((x) => x.is_default) ?? usable.find((x) => x.preset === 'phone-mid') ?? usable[0] ?? p.items[0])?.id ?? ''
      pickCompatibleImage()
    } catch (e) {
      error.value = e
    }
  },
)

// Keep the selected image compatible with the profile's ABI and runnable now (real Android once it is set
// up, the simulated engine until then).
function pickCompatibleImage() {
  const abi = profiles.value.find((p) => p.id === profileId.value)?.abi
  const current = images.value.find((i) => i.id === imageId.value)
  if (current && current.approved && current.abi === abi && canRun(current, avail.value)) return
  imageId.value = defaultImage(images.value, abi, avail.value)?.id ?? images.value.find((i) => i.approved && canRun(i, avail.value))?.id ?? ''
}
function unavailable(i: Image): string {
  if (!i.approved) return ' — not approved'
  if (canRun(i, avail.value)) return ''
  return s.localMode ? ' — not set up on this computer' : ' — no online worker can run it'
}
// Real Android is in the catalog but this computer cannot run it yet.
const realNotSetUp = computed(() => s.localMode && images.value.some((i) => i.engine === 'avd' && i.approved && !canRun(i, avail.value)))
watch(profileId, () => pickCompatibleImage())

const selectedImage = computed(() => images.value.find((i) => i.id === imageId.value))
const selectedProfile = computed(() => profiles.value.find((p) => p.id === profileId.value))
// What the chosen image's engine cannot give this profile, and what it gives but does not enforce.
const profileProblem = computed(() =>
  selectedProfile.value && selectedImage.value ? profileFit(selectedProfile.value, workers.value, selectedImage.value.engine) : '',
)
const unenforced = computed(() => notEnforced(selectedImage.value?.engine, selectedProfile.value?.abi, workers.value))
function profileLabel(p: Profile): string {
  const why = profileFit(p, workers.value)
  const gb = p.ram_mb % 1024 === 0 ? `${p.ram_mb / 1024} GB` : `${p.ram_mb} MB`
  return `${p.name}${p.is_default ? ' (default)' : ''} — ${p.cpu_cores} vCPU, ${gb}, ${p.width}×${p.height}, ${p.abi}` + (why ? ` — ${s.localMode ? "this computer can't run it" : 'no worker can run it'}: ${why}` : '')
}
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
      <Field label="Hardware template" for="dev-profile">
        <select id="dev-profile" v-model="profileId" class="w-full" required>
          <option v-for="p in profiles" :key="p.id" :value="p.id" :disabled="!!profileFit(p, workers)">{{ profileLabel(p) }}</option>
        </select>
        <p class="mt-1 text-xs text-muted">
          Screen, memory, CPUs and storage of the new device.
          <RouterLink to="/catalog" class="text-brand underline" @click="emit('close')">Edit templates</RouterLink>
        </p>
      </Field>
      <Field label="Android image" for="dev-image" hint="Only approved images can be used. Approve images in Catalog.">
        <select id="dev-image" v-model="imageId" class="w-full" required>
          <option v-for="i in images" :key="i.id" :value="i.id" :disabled="!!unavailable(i)">{{ i.name }} ({{ i.engine }}, {{ i.abi }}){{ unavailable(i) }}</option>
        </select>
      </Field>
      <p v-if="realNotSetUp" class="rounded-md bg-surface px-3 py-2 text-xs" data-testid="real-not-set-up">
        Real Android is not set up on this computer yet, so only simulated (MOCK) devices can be created.
        <RouterLink to="/setup/android" class="font-medium text-brand underline">Set up real Android</RouterLink>
      </p>
      <p v-if="abiMismatch" class="text-xs text-warn">Profile and image ABIs differ; placement will reject this combination.</p>
      <p v-else-if="profileProblem" class="text-xs text-warn" data-testid="profile-too-big">
        The {{ selectedImage?.engine }} engine cannot give this template: {{ profileProblem }}. Pick a smaller template.
      </p>
      <p v-if="unenforced.length" class="text-xs text-muted" data-testid="profile-not-enforced">
        The {{ selectedImage?.engine }} engine does not limit {{ unenforced.join(', ') }}: the device gets what the host has.
      </p>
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
