import { Composition } from 'remotion'
import { RuloDemo, DURATION, FPS, W, H } from './RuloDemo'
import { CloudDemo, CLOUD_DURATION } from './CloudDemo'
import { ImportDemo, IMPORT_DURATION } from './ImportDemo'

export const Root = () => (
  <>
    <Composition
      id="RuloDemo"
      component={RuloDemo}
      durationInFrames={DURATION}
      fps={FPS}
      width={W}
      height={H}
    />
    <Composition
      id="CloudDemo"
      component={CloudDemo}
      durationInFrames={CLOUD_DURATION}
      fps={FPS}
      width={W}
      height={H}
    />
    <Composition
      id="ImportDemo"
      component={ImportDemo}
      durationInFrames={IMPORT_DURATION}
      fps={FPS}
      width={W}
      height={H}
    />
  </>
)
